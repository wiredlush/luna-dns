package engine

import (
	"bytes"
	"net"
	"strings"
	"testing"

	"github.com/wiredlush/luna-dns/pkg/cache"
	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

func wireFixture(t testing.TB) *Engine {
	t.Helper()
	e, err := NewEngine(&config.Config{Hosts: []config.Host{{Host: "local.example", IP: "192.0.2.1"}, {Host: "*.internal.example", IP: "192.0.2.2"}}})
	if err != nil {
		t.Fatal(err)
	}
	e.SetBlocklist([]string{"*.ads.example", "local.example"})
	q := new(dns.Msg).SetQuestion("warm.example.", dns.TypeA)
	k, _ := cache.KeyFor(q)
	r := new(dns.Msg).SetReply(q)
	r.RecursionAvailable = true
	r.Answer = []dns.RR{addressRecord(q.Question[0].Name, "192.0.2.3")}
	e.cache.Store(k, r)
	return e
}

func TestWireReplies(t *testing.T) {
	e := wireFixture(t)
	for _, tc := range []struct {
		name string
		typ  uint16
		src  QuerySource
		ip   string
	}{
		{"LoCaL.Example.", dns.TypeA, SourceLocal, "192.0.2.1"},
		{"a.b.internal.example.", dns.TypeA, SourceLocal, "192.0.2.2"},
		{"banner.ads.example.", dns.TypeA, SourceBlocked, "0.0.0.0"},
		{"banner.ads.example.", dns.TypeAAAA, SourceBlocked, "::"},
		{"WARM.EXAMPLE.", dns.TypeA, SourceCache, "192.0.2.3"},
	} {
		q := new(dns.Msg).SetQuestion(tc.name, tc.typ)
		if tc.src != SourceCache {
			q.CheckingDisabled = true
			q.RecursionDesired = false
		}
		buf, err := q.PackBuffer(make([]byte, 4096))
		if err != nil {
			t.Fatal(err)
		}
		n, domain, typ, source := e.fastUDP(buf)
		if n == 0 || domain != strings.ToLower(strings.TrimSuffix(tc.name, ".")) || typ != tc.typ || source != tc.src {
			t.Fatal(tc, n, domain, typ, source)
		}
		m := new(dns.Msg)
		if err := m.Unpack(buf[:n]); err != nil {
			t.Fatal(err)
		}
		if m.Id != q.Id || !m.Response || !m.RecursionAvailable || m.RecursionDesired != q.RecursionDesired || m.CheckingDisabled != q.CheckingDisabled || m.Rcode != 0 || len(m.Question) != 1 || m.Question[0] != q.Question[0] || len(m.Answer) != 1 || m.Answer[0].Header().Name != tc.name || m.Answer[0].Header().Ttl == 0 {
			t.Fatal(m)
		}
		var ip net.IP
		switch rr := m.Answer[0].(type) {
		case *dns.A:
			ip = rr.A
		case *dns.AAAA:
			ip = rr.AAAA
		}
		if ip.String() != tc.ip {
			t.Fatal(m)
		}
	}
}

func TestWireRuleUpdates(t *testing.T) {
	e := wireFixture(t)
	q := new(dns.Msg).SetQuestion("mixed.example.", dns.TypeA)
	check := func(ip string) {
		t.Helper()
		q.Id++
		q.CheckingDisabled = !q.CheckingDisabled
		q.RecursionDesired = !q.RecursionDesired
		buf, err := q.PackBuffer(make([]byte, 4096))
		if err != nil {
			t.Fatal(err)
		}
		n, _, _, _ := e.fastUDP(buf)
		if ip == "" {
			if n != 0 {
				t.Fatal("stale rule")
			}
			return
		}
		m := new(dns.Msg)
		if n == 0 || m.Unpack(buf[:n]) != nil || m.Id != q.Id || m.RecursionDesired != q.RecursionDesired || m.CheckingDisabled != q.CheckingDisabled || len(m.Answer) != 1 || m.Answer[0].(*dns.A).A.String() != ip {
			t.Fatalf("want %s, got %v", ip, m)
		}
	}
	e.AddBlocklistEntry("mixed.example")
	check("0.0.0.0")
	check("0.0.0.0")
	e.AddHostEntry("mixed.example", "192.0.2.4")
	check("192.0.2.4")
	e.RemoveHostEntry("mixed.example")
	check("0.0.0.0")
	e.RemoveBlocklistEntry("mixed.example")
	check("")
	e.SetBlocklist([]string{"mixed.example"})
	check("0.0.0.0")
	e.SetHosts([]config.Host{{Host: "mixed.example", IP: "192.0.2.5"}})
	check("192.0.2.5")
	e.SetHosts(nil)
	check("0.0.0.0")
	e.NewBlocklistBuilder().Apply()
	check("")
}

func TestWireFallback(t *testing.T) {
	e := wireFixture(t)
	q := new(dns.Msg).SetQuestion("local.example.", dns.TypeA)
	raw, _ := q.Pack()
	check := func(raw []byte, capacity int) {
		t.Helper()
		buf := make([]byte, len(raw), capacity)
		copy(buf, raw)
		if n, _, _, _ := e.fastUDP(buf); n != 0 || !bytes.Equal(buf, raw) {
			t.Fatalf("invalid fallback for %x", raw)
		}
	}
	for i := range raw {
		check(raw[:i], 4096)
	}
	check(raw, len(raw))
	for _, idx := range []int{2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, len(raw) - 5, len(raw) - 1} {
		b := bytes.Clone(raw)
		b[idx] = 0xff
		check(b, 4096)
	}
	for _, msg := range []*dns.Msg{q.Copy().SetEdns0(1232, true), new(dns.Msg).SetQuestion("local.example.", dns.TypeMX), new(dns.Msg).SetQuestion("miss.example.", dns.TypeA)} {
		b, _ := msg.Pack()
		check(b, 4096)
	}
	e.SetForwarders(nil)
	b, _ := new(dns.Msg).SetQuestion("warm.example.", dns.TypeA).Pack()
	check(b, 4096)
}

func BenchmarkFastUDP(b *testing.B) {
	e := wireFixture(b)
	for _, name := range []string{"local.example.", "warm.example.", "miss.example.", "x.ads.example."} {
		b.Run(name, func(b *testing.B) {
			raw, _ := new(dns.Msg).SetQuestion(name, dns.TypeA).Pack()
			buf := make([]byte, len(raw), 4096)
			b.ReportAllocs()
			for b.Loop() {
				copy(buf, raw)
				n, _, _, _ := e.fastUDP(buf)
				if (n == 0) != (name == "miss.example.") {
					b.Fatal(name)
				}
			}
		})
	}
}

func FuzzFastUDP(f *testing.F) {
	e := wireFixture(f)
	for _, name := range []string{"local.example.", "x.ads.example.", "warm.example.", "."} {
		for _, typ := range []uint16{dns.TypeA, dns.TypeAAAA} {
			raw, _ := new(dns.Msg).SetQuestion(name, typ).Pack()
			f.Add(raw)
		}
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > 4096 {
			return
		}
		buf := make([]byte, len(raw), 4096)
		copy(buf, raw)
		n, domain, typ, _ := e.fastUDP(buf)
		if n == 0 {
			if !bytes.Equal(raw, buf) {
				t.Fatal("request altered on fallback")
			}
			return
		}
		q, m := new(dns.Msg), new(dns.Msg)
		if q.Unpack(raw) != nil || m.Unpack(buf[:n]) != nil || len(q.Question) != 1 || len(m.Question) != 1 || q.Question[0] != m.Question[0] || m.Id != q.Id || !m.Response || len(m.Answer) != 1 || m.Answer[0].Header().Rrtype != typ || domain != strings.ToLower(strings.TrimSuffix(q.Question[0].Name, ".")) {
			t.Fatal("invalid reply")
		}
	})
}
