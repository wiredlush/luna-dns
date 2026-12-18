package cache

import (
	"encoding/binary"
	"net"
	"testing"
	"time"

	"github.com/wiredlush/luna-dns/pkg/dns"
)

func plainIPv4() (Key, *dns.Msg) {
	m := sample("Host.Example.", 100)
	m.Response = true
	m.Authoritative = true
	m.RecursionAvailable = true
	m.Answer[0].(*dns.A).A = net.IPv4(192, 0, 2, 1)
	k := Key{Name: "host.example", Type: dns.TypeA, Class: dns.ClassINET, Revision: 7}
	return k, m
}

func TestIPv4MatchesFullReply(t *testing.T) {
	now := time.Now()
	c := NewCache(time.Minute)
	c.now = func() time.Time { return now }
	k, m := plainIPv4()
	for bits := range 4 {
		k.RecursionDesired = bits&1 != 0
		k.CheckingDisabled = bits&2 != 0
		c.Store(k, m)
		now = now.Add(1800 * time.Millisecond)
		ip, ttl, flags, ok := c.LookupIPv4(k)
		dst := &dns.Msg{MsgHdr: dns.MsgHdr{RecursionDesired: k.RecursionDesired, CheckingDisabled: k.CheckingDisabled}, Question: m.Question}
		hit, _ := c.LookupInto(k, dst)
		packed, err := dst.Pack()
		if err != nil {
			t.Fatal(err)
		}
		if !ok || !hit || ip != [4]byte{192, 0, 2, 1} || ttl != 59 || ttl != dst.Answer[0].Header().Ttl || flags != binary.BigEndian.Uint16(packed[2:4]) {
			t.Fatal(bits, ip, ttl, flags, dst)
		}
	}
	k.Revision++
	if _, _, _, ok := c.LookupIPv4(k); ok {
		t.Fatal("old revision")
	}
}

func TestIPv4RefreshAndExpiry(t *testing.T) {
	now := time.Now()
	c := NewCache(time.Hour)
	c.now = func() time.Time { return now }
	k, m := plainIPv4()
	c.Store(k, m)
	for range popularHits - 1 {
		if _, _, _, ok := c.LookupIPv4(k); !ok {
			t.Fatal("early miss")
		}
	}
	now = now.Add(90 * time.Second)
	if _, _, _, ok := c.LookupIPv4(k); ok {
		t.Fatal("skipped refresh")
	}
	if _, refresh := c.LookupFresh(k); !refresh {
		t.Fatal("consumed hint")
	}
	if _, ttl, _, ok := c.LookupIPv4(k); !ok || ttl != 10 {
		t.Fatal(ttl)
	}
	now = now.Add(10 * time.Second)
	if _, _, _, ok := c.LookupIPv4(k); ok {
		t.Fatal("expired hit")
	}
}

func TestIPv4RejectsComplexReplies(t *testing.T) {
	c := NewCache(time.Minute)
	for i, mutate := range []func(*Key, *dns.Msg){
		func(k *Key, m *dns.Msg) { m.Question[0].Name = "other.example." },
		func(k *Key, m *dns.Msg) { m.Answer[0].Header().Name = "other.example." },
		func(k *Key, m *dns.Msg) { m.Answer = append(m.Answer, m.Answer[0]) },
		func(k *Key, m *dns.Msg) { m.Ns = m.Answer },
		func(k *Key, m *dns.Msg) { m.SetEdns0(1232, true) },
		func(k *Key, m *dns.Msg) { m.AuthenticatedData = true },
		func(k *Key, m *dns.Msg) { k.DNSSEC = true },
		func(k *Key, m *dns.Msg) { k.UDPSize = 512 },
		func(k *Key, m *dns.Msg) { m.Answer[0].(*dns.A).A = nil },
	} {
		k, m := plainIPv4()
		mutate(&k, m)
		c.Store(k, m)
		if _, _, _, ok := c.LookupIPv4(k); ok {
			t.Fatal(i)
		}
	}
}

func BenchmarkLookupIPv4(b *testing.B) {
	c := NewCache(time.Hour)
	k, m := plainIPv4()
	c.Store(k, m)
	for b.Loop() {
		if _, _, _, ok := c.LookupIPv4(k); !ok {
			b.Fatal("miss")
		}
	}
}
