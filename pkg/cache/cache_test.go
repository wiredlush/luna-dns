package cache

import (
	"context"
	"github.com/wiredlush/luna-dns/pkg/dns"

	"strconv"
	"sync"
	"testing"
	"time"
)

func sample(name string, ttl uint32) *dns.Msg {
	m := new(dns.Msg).SetQuestion(name, dns.TypeA)
	m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: name, Ttl: ttl, Rrtype: dns.TypeA, Class: dns.ClassINET}}}
	return m
}

func TestExpiryAndOwnership(t *testing.T) {
	now := time.Now()
	c := NewCache(time.Minute)
	c.now = func() time.Time { return now }
	q := sample("Test.example.", 120)
	c.Insert(q.Question, q.Answer)
	q.Question[0].Name = "test.example"
	q.Answer[0].Header().Ttl = 0
	got := c.Search(q.Question)
	if got[0].Header().Ttl != 60 {
		t.Fatal(got)
	}
	got[0].Header().Ttl = 1
	now = now.Add(2 * time.Second)
	if c.Search(q.Question)[0].Header().Ttl != 58 {
		t.Fatal("mutated entry")
	}
	short := sample("short.example.", 1)
	q.Answer[0].Header().Ttl = 100
	c.Insert(q.Question, append(q.Answer, short.Answer...))
	now = now.Add(1250 * time.Millisecond)
	if c.Search(q.Question) != nil || c.deleteOldEntries() != 1 {
		t.Fatal("expired RRset")
	}
	for _, invalid := range []*dns.Msg{sample("zero.example.", 0), sample("error.example.", 10), sample("truncated.example.", 10)} {
		if invalid.Question[0].Name == "error.example." {
			invalid.Rcode = dns.RcodeServerFailure
		}
		if invalid.Question[0].Name == "truncated.example." {
			invalid.Truncated = true
		}
		c.Store(Key{}, invalid)
	}
	if c.Len() != 0 {
		t.Fatal("invalid response cached")
	}
}

func TestKeysAndCapacity(t *testing.T) {
	c := WithCapacity(time.Minute, 2)
	m := sample("one.example.", 30)
	c.Insert(m.Question, m.Answer)
	q := m.Question[0]
	for _, v := range []dns.Question{{Name: q.Name, Qtype: dns.TypeAAAA, Qclass: q.Qclass}, {Name: q.Name, Qtype: q.Qtype, Qclass: dns.ClassCHAOS}} {
		if c.Search([]dns.Question{v}) != nil {
			t.Fatal("key collision")
		}
	}
	for _, name := range []string{"two.example.", "three.example."} {
		m := sample(name, 20)
		c.Insert(m.Question, m.Answer)
	}
	if c.Len() != 2 || c.Search(m.Question) != nil {
		t.Fatal("eviction")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not stop")
	}
}

func BenchmarkCache(b *testing.B) {
	c := NewCache(time.Hour)
	m := sample("host.example.org.", 3600)
	c.Insert(m.Question, m.Answer)
	b.Run("hit", func(b *testing.B) {
		for b.Loop() {
			c.Search(m.Question)
		}
	})
	b.Run("parallel", func(b *testing.B) {
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				c.Search(m.Question)
			}
		})
	})
	miss := sample("miss.example.", 1)
	b.Run("miss", func(b *testing.B) {
		for b.Loop() {
			c.Search(miss.Question)
		}
	})
}

func TestEDNSKeys(t *testing.T) {
	m := new(dns.Msg).SetQuestion("MiXeD.test.", dns.TypeA)
	plain, _ := KeyFor(m)
	m.SetEdns0(1232, false)
	edns, ok := KeyFor(m)
	if !ok || edns == plain {
		t.Fatal("missing EDNS distinction")
	}
	m.IsEdns0().SetDo()
	signed, ok := KeyFor(m)
	if !ok || signed == edns {
		t.Fatal("missing DNSSEC distinction")
	}
	m.IsEdns0().Option = []dns.EDNS0{&dns.EDNS0_COOKIE{}}
	if _, ok := KeyFor(m); ok {
		t.Fatal("shared cookie")
	}
}

func BenchmarkChurn(b *testing.B) {
	c := WithCapacity(time.Hour, 1024)
	m := sample("host.example.", 3600)
	i := 0
	for b.Loop() {
		i++
		c.Store(Key{Name: strconv.Itoa(i)}, m)
	}
	b.ReportMetric(float64(c.Len()), "entries")
}

func TestConcurrentOwnership(t *testing.T) {
	c := WithCapacity(time.Hour, 8)
	m := sample("host.example.", 3600)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			for j := range 100 {
				key := Key{Name: strconv.Itoa((i + j) % 16)}
				c.Store(key, m)
				if hit := c.Lookup(key); hit != nil {
					if hit.Answer[0].Header().Ttl < 3590 {
						t.Error("shared mutation")
					}
					hit.Answer[0].Header().Ttl = 0
				}
			}
		})
	}
	wg.Wait()
	if c.Len() > 8 {
		t.Fatal(c.Len())
	}
}

func BenchmarkCacheContention(b *testing.B) {
	for _, n := range []int{1, 16} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			var keys [1024]Key
			c := newCache(time.Hour, DefaultCapacity, n)
			m := sample("host.example.", 3600)
			for i := range keys {
				k := Key{Name: strconv.Itoa(i) + ".test"}
				keys[i] = k
				c.Store(k, m)
			}
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				i := 0
				for pb.Next() {
					k := keys[i%len(keys)]
					if i%20 == 0 {
						c.Store(k, m)
					} else {
						c.Lookup(k)
					}
					i++
				}
			})
		})
	}
}
