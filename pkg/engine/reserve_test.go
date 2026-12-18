package engine

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

func TestReserveOwnsUnusedSockets(t *testing.T) {
	server := upstream(t, "udp", success)
	addr := netip.MustParseAddrPort(server.Addr)
	r := newReserve(addr)
	var sockets []*net.UDPConn
	defer func() {
		r.close()
		for _, c := range sockets {
			c.Close()
		}
	}()
	for range cap(r.ready) {
		select {
		case c := <-r.ready:
			for _, previous := range sockets {
				if previous.LocalAddr().String() == c.LocalAddr().String() {
					t.Fatal("duplicate port in reserve")
				}
			}
			sockets = append(sockets, c)
		case <-time.After(2 * time.Second):
			t.Fatal("reserve did not fill")
		}
	}
	select {
	case <-r.done:
		if len(r.ready) != 0 {
			t.Fatal("unused sockets were retained after expiry")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("idle reserve did not stop")
	}
}

func TestReserveReset(t *testing.T) {
	server := upstream(t, "udp", success)
	var pool upstreamPool
	gen := pool.prioritize([]config.DNS{server})
	defer pool.reset()
	pool.observe(server, time.Millisecond, false, gen)
	q := new(dns.Msg).SetQuestion("forward.test.", dns.TypeA).SetEdns0(1232, true)
	m, err := pool.exchangeUntil(server, q, gen, time.Now().Add(time.Second))
	if err != nil || m.Id != q.Id || len(m.Answer) != 1 {
		t.Fatal(m, err)
	}
	r := pool.peers[server].reserve
	if r == nil {
		t.Fatal("missing reserve for busy peer")
	}
	pool.reset()
	select {
	case <-r.done:
		if len(r.ready) != 0 {
			t.Fatal("reset retained connected sockets")
		}
	default:
		t.Fatal("reset left a worker running")
	}
}
