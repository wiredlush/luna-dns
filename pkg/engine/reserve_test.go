package engine

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

func reserveSocket(t *testing.T, addr *net.UDPAddr) *udpSocket {
	t.Helper()
	c, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &udpSocket{conn: c, expires: time.Now().Add(udpLifetime)}
}

func checkClosed(t *testing.T, socket *udpSocket) {
	t.Helper()
	if err := socket.conn.SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("socket still open: %v", err)
	}
}

func TestReserveRotation(t *testing.T) {
	server := upstream(t, "udp", success)
	addr := net.UDPAddrFromAddrPort(netip.MustParseAddrPort(server.Addr))
	r := &udpReserve{limit: udpMinPorts + 1}
	defer r.close()
	ports := make(map[string]bool)
	var newest *udpSocket
	for range r.limit {
		s := reserveSocket(t, addr)
		s.ids[0] = 1234
		s.uses = 1
		ports[s.conn.LocalAddr().String()] = true
		r.put(s)
		newest = s
	}
	if len(ports) != r.limit {
		t.Fatal("duplicate source port")
	}
	if r.take(1234) != nil {
		t.Fatal("repeated transaction ID on a socket")
	}
	extra := reserveSocket(t, addr)
	r.put(extra)
	checkClosed(t, extra)
	for range 64 {
		s := r.take(5678)
		if s == nil || s == newest {
			t.Fatal("failed to rotate source port")
		}
		r.put(s)
		newest = s
	}
	s := r.take(5678)
	if s == nil {
		t.Fatal("no socket available")
	}
	s.uses = udpMaxUses
	r.put(s)
	checkClosed(t, s)
}

func TestReserveOwnsUnusedSockets(t *testing.T) {
	server := upstream(t, "udp", success)
	addr := net.UDPAddrFromAddrPort(netip.MustParseAddrPort(server.Addr))
	r := &udpReserve{limit: udpMinPorts}
	defer r.close()
	s := reserveSocket(t, addr)
	r.put(s)
	deadline := time.Now().Add(3 * time.Second)
	for {
		r.mu.Lock()
		empty := len(r.idle) == 0 && r.timer == nil
		r.mu.Unlock()
		if empty {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("idle reserve did not stop")
		}
		time.Sleep(10 * time.Millisecond)
	}
	checkClosed(t, s)
}

func TestReserveReset(t *testing.T) {
	server := upstream(t, "udp", success)
	var pool upstreamPool
	gen := pool.prioritize([]config.DNS{server})
	defer pool.reset()
	q := new(dns.Msg).SetQuestion("forward.test.", dns.TypeA).SetEdns0(1232, true)
	m, err := pool.exchangeUntil(server, q, gen, time.Now().Add(time.Second))
	if err != nil || m.Id != q.Id || len(m.Answer) != 1 {
		t.Fatal(m, err)
	}
	r := pool.peers[server].reserve
	if r == nil {
		t.Fatal("no reserve")
	}
	r.mu.Lock()
	idle := append([]*udpSocket(nil), r.idle...)
	r.mu.Unlock()
	if len(idle) != 1 {
		t.Fatal("missing reserved socket")
	}
	late := reserveSocket(t, net.UDPAddrFromAddrPort(netip.MustParseAddrPort(server.Addr)))
	pool.reset()
	r.put(late)
	checkClosed(t, late)
	checkClosed(t, idle[0])
}

func TestReserveDropsInvalidResponses(t *testing.T) {
	server := upstream(t, "udp", func(w dns.ResponseWriter, q *dns.Msg) {
		q.Question[0].Name = "unrelated.example."
		success(w, q)
	})
	var pool upstreamPool
	gen := pool.prioritize([]config.DNS{server})
	defer pool.reset()
	q := new(dns.Msg).SetQuestion("expected.example.", dns.TypeA)
	reply, err := pool.exchangeUntil(server, q, gen, time.Now().Add(time.Second))
	if err != nil || matchesQuestion(q, reply) {
		t.Fatal(reply, err)
	}
	if _, err := pool.exchangeUntil(server, q, gen, time.Now().Add(-time.Second)); err == nil {
		t.Fatal("expected expired deadline")
	}
	r := pool.peers[server].reserve
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.idle) != 0 {
		t.Fatal("kept socket after invalid response or timeout")
	}
}

func TestUDPDelayedDuplicates(t *testing.T) {
	ports := make(chan string, 512)
	server := upstream(t, "udp", func(w dns.ResponseWriter, q *dns.Msg) {
		ports <- w.RemoteAddr().String()
		success(w, q)
		success(w, q)
	})
	var pool upstreamPool
	gen := pool.prioritize([]config.DNS{server})
	defer pool.reset()
	seen := make(map[string]bool)
	for i := range cap(ports) {
		q := new(dns.Msg).SetQuestion(fmt.Sprintf("q%d.example.", i), dns.TypeA)
		q.Id = uint16(i)
		m, err := pool.exchangeUntil(server, q, gen, time.Now().Add(time.Second))
		if err != nil || m.Id != q.Id || !matchesQuestion(q, m) || len(m.Answer) != 1 {
			t.Fatalf("query %d: %v %v", i, m, err)
		}
		seen[<-ports] = true
	}
	if len(seen) < udpMinPorts || len(seen) == cap(ports) {
		t.Fatalf("expected rotation and reuse, saw %d ports", len(seen))
	}
}
