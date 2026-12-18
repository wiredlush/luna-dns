package cache

import (
	"net"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wiredlush/luna-dns/pkg/dns"
)

func negativeReply(rcode int) *dns.Msg {
	q := new(dns.Msg).SetQuestion("missing.example.", dns.TypeA)
	m := new(dns.Msg).SetRcode(q, rcode)
	m.Ns = []dns.RR{&dns.SOA{Hdr: dns.RR_Header{Name: "example.", Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: 60}, Minttl: 20, Ns: "ns.example.", Mbox: "admin.example."}}
	return m
}

func TestNegativeCache(t *testing.T) {
	for _, rcode := range []int{dns.RcodeSuccess, dns.RcodeNameError} {
		for _, tc := range []struct{ ttl, minimum, limit, want uint32 }{{60, 20, 90, 20}, {10, 20, 90, 10}, {60, 20, 5, 5}} {
			now := time.Now()
			c := NewCache(time.Duration(tc.limit) * time.Second)
			c.now = func() time.Time { return now }
			c.SetStaleTTL(time.Minute)
			m := negativeReply(rcode)
			m.Ns[0].Header().Ttl = tc.ttl
			m.Ns[0].(*dns.SOA).Minttl = tc.minimum
			k, _ := KeyFor(&dns.Msg{Question: m.Question})
			c.Store(k, m)
			now = now.Add(2 * time.Second)
			m.Ns[0].Header().Ttl = 0
			got := c.Lookup(k)
			if got == nil || got.Rcode != rcode || got.Ns[0].Header().Ttl != tc.want-2 {
				t.Fatal(got)
			}
			k.Type = dns.TypeAAAA
			if c.Lookup(k) != nil {
				t.Fatal("cross-type negative hit")
			}
			k.Type = dns.TypeA
			now = now.Add(time.Duration(tc.want-3) * time.Second)
			for range 10 {
				if _, refresh := c.LookupFresh(k); refresh {
					t.Fatal("negative refresh")
				}
			}
			now = now.Add(time.Second)
			if c.Lookup(k) != nil || c.LookupStale(k) != nil || c.deleteOldEntries() != 1 {
				t.Fatal("expired negative")
			}
		}
	}
}

func TestInvalidNegative(t *testing.T) {
	for _, change := range []func(*dns.Msg){
		func(m *dns.Msg) { m.Ns = nil },
		func(m *dns.Msg) { m.Ns[0].(*dns.SOA).Minttl = 0 },
		func(m *dns.Msg) { m.Ns[0].Header().Ttl = 0 },
		func(m *dns.Msg) { m.Ns[0].Header().Name = "otherexample." },
		func(m *dns.Msg) { m.Ns[0].Header().Class = dns.ClassCHAOS },
		func(m *dns.Msg) { m.Ns = append(m.Ns, m.Ns[0]) },
		func(m *dns.Msg) { m.Truncated = true },
		func(m *dns.Msg) { m.Rcode = dns.RcodeServerFailure },
	} {
		c := NewCache(time.Minute)
		m := negativeReply(dns.RcodeNameError)
		k, _ := KeyFor(&dns.Msg{Question: m.Question})
		change(m)
		c.Store(k, m)
		if c.Len() != 0 {
			t.Fatal(m)
		}
	}
}

func TestRefreshHintAndEviction(t *testing.T) {
	now := time.Now()
	c := WithCapacity(time.Hour, 2)
	c.now = func() time.Time { return now }
	m := sample("popular.example.", 100)
	k, _ := KeyFor(&dns.Msg{Question: m.Question})
	c.Store(k, m)
	for range 4 {
		if _, refresh := c.LookupFresh(k); refresh {
			t.Fatal("early refresh")
		}
	}
	c.Store(Key{Name: "cold"}, m)
	c.Store(Key{Name: "new"}, m)
	if c.Lookup(Key{Name: "cold"}) != nil {
		t.Fatal("cold item retained")
	}
	now = now.Add(90 * time.Second)
	var wg sync.WaitGroup
	var hints atomic.Int32
	for range 100 {
		wg.Go(func() {
			if msg, refresh := c.LookupFresh(k); msg == nil {
				t.Error("missing popular entry")
			} else if refresh {
				hints.Add(1)
			}
		})
	}
	wg.Wait()
	if hints.Load() != 1 {
		t.Fatal(hints.Load())
	}
	now = now.Add(10 * time.Second)
	if hit, _ := c.LookupFresh(k); hit != nil {
		t.Fatal("refresh extended expiry")
	}
}

func TestServeStale(t *testing.T) {
	for _, kind := range []string{"plain", "authenticated", "DO", "signed", "off"} {
		c := NewCache(time.Hour)
		now := time.Now()
		c.now = func() time.Time { return now }
		if kind != "off" {
			c.SetStaleTTL(time.Minute)
		}
		m := sample("host.example.", 10)
		switch kind {
		case "authenticated":
			m.AuthenticatedData = true
		case "DO":
			m.SetEdns0(1232, true)
		case "signed":
			m.Ns = []dns.RR{&dns.RawRR{Hdr: dns.RR_Header{Rrtype: dns.TypeRRSIG, Ttl: 20}}}
		}
		k := Key{Name: "host.example", DNSSEC: kind == "DO"}
		c.Store(k, m)
		if c.LookupStale(k) != nil {
			t.Fatal("live")
		}
		now = now.Add(10 * time.Second)
		c.deleteOldEntries()
		if c.Lookup(k) != nil {
			t.Fatal("stale served as fresh")
		}
		stale := c.LookupStale(k)
		if kind == "plain" {
			if stale == nil || stale.AuthenticatedData || stale.Answer[0].Header().Ttl != 0 {
				t.Fatal(stale)
			}
		} else if stale != nil {
			t.Fatal(kind)
		}
		now = now.Add(time.Minute)
		c.deleteOldEntries()
		if c.LookupStale(k) != nil || c.Len() != 0 {
			t.Fatal("grace expired")
		}
	}
}

func TestAddressOwnership(t *testing.T) {
	for _, kind := range []uint16{dns.TypeA, dns.TypeAAAA} {
		m := sample("host.example.", 60)
		m.Question[0].Qtype = kind
		if kind == dns.TypeA {
			m.Answer[0].(*dns.A).A = net.IPv4(192, 0, 2, 1).To4()
		} else {
			m.Answer[0] = &dns.AAAA{Hdr: dns.RR_Header{Ttl: 60, Rrtype: dns.TypeAAAA}, AAAA: net.ParseIP("2001:db8::1")}
		}
		k := Key{Name: "host.example", Type: kind}
		c := NewCache(time.Hour)
		c.Store(k, m)
		first, second := c.Lookup(k), c.Lookup(k)
		first.Question[0].Name = "changed."
		if kind == dns.TypeA {
			first.Answer[0].(*dns.A).A[0]++
		} else {
			first.Answer[0].(*dns.AAAA).AAAA[0]++
		}
		if second.Question[0].Name != "host.example." || reflect.DeepEqual(second.Answer[0], first.Answer[0]) {
			t.Fatal("mutable alias")
		}
	}
}

func BenchmarkLookupFresh(b *testing.B) {
	c := NewCache(time.Hour)
	m := sample("host.example.", 3600)
	m.Answer[0].(*dns.A).A = net.IPv4(192, 0, 2, 1).To4()
	k := Key{Name: "host.example", Type: dns.TypeA, Class: dns.ClassINET}
	c.Store(k, m)
	b.Run("hit", func(b *testing.B) {
		for b.Loop() {
			c.LookupFresh(k)
		}
	})
	b.Run("into", func(b *testing.B) {
		dst := new(dns.Msg).SetReply(m)
		for b.Loop() {
			c.LookupInto(k, dst)
		}
	})
	b.Run("unpack", func(b *testing.B) {
		wire, err := m.Pack()
		if err != nil {
			b.Fatal(err)
		}
		for b.Loop() {
			var dst dns.Msg
			if err := dst.Unpack(wire); err != nil {
				b.Fatal(err)
			}
		}
	})
	k.Name = "miss.example"
	b.Run("miss", func(b *testing.B) {
		for b.Loop() {
			c.LookupFresh(k)
		}
	})
}

func TestDefinitiveResponseSupersedesStale(t *testing.T) {
	c := NewCache(time.Hour)
	c.SetStaleTTL(time.Minute)
	now := time.Now()
	c.now = func() time.Time { return now }
	m := sample("missing.example.", 1)
	k, _ := KeyFor(&dns.Msg{Question: m.Question})
	c.Store(k, m)
	now = now.Add(2 * time.Second)
	c.Store(k, negativeReply(dns.RcodeServerFailure))
	if c.LookupStale(k) == nil {
		t.Fatal("transient error invalidated retained data")
	}
	nx := negativeReply(dns.RcodeNameError)
	nx.Ns = nil
	c.Store(k, nx)
	if c.LookupStale(k) != nil {
		t.Fatal("retained superseded data")
	}
}

func TestLookupInto(t *testing.T) {
	c := NewCache(time.Minute)
	for _, m := range []*dns.Msg{sample("missing.example.", 60), negativeReply(dns.RcodeNameError)} {
		m.Response = true
		m.RecursionAvailable = true
		k, _ := KeyFor(&dns.Msg{Question: m.Question})
		c.Store(k, m)
		q := new(dns.Msg).SetQuestion("MISSING.example.", dns.TypeA)
		q.Id = 4738
		q.CheckingDisabled = true
		q.RecursionDesired = false
		dst := new(dns.Msg).SetReply(q)
		if hit, _ := c.LookupInto(k, dst); !hit || dst.Id != q.Id || dst.RecursionDesired || !dst.CheckingDisabled || !dst.RecursionAvailable || dst.Question[0] != q.Question[0] || dst.Rcode != m.Rcode || len(dst.Answer) != len(m.Answer) || len(dst.Ns) != len(m.Ns) {
			t.Fatal(dst)
		}
	}
}
