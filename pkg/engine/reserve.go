package engine

import (
	"net"
	"net/netip"
	"time"

	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

type udpReserve struct {
	ready chan *net.UDPConn
	stop  chan struct{}
	done  chan struct{}
}

func (p *upstreamPool) datagram(s config.DNS, addr netip.AddrPort, q *dns.Msg, gen uint64, deadline time.Time) (*dns.Msg, error) {
	p.mu.Lock()
	var conn *net.UDPConn
	if v := p.peers[s]; gen == p.generation && v != nil {
		if v.reserve == nil && len(p.peers) <= 8 && !v.failed && time.Since(v.last) < 100*time.Millisecond {
			v.reserve = newReserve(addr)
		}
		if r := v.reserve; r != nil {
			select {
			case conn = <-r.ready:
			case <-r.done:
				v.reserve = nil
			default:
			}
		}
	}
	p.mu.Unlock()
	if conn == nil {
		var err error
		conn, err = net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(addr))
		if err != nil {
			return nil, err
		}
	}
	defer conn.Close()
	return dns.ExchangeUDP(conn, q, deadline)
}

func newReserve(addr netip.AddrPort) *udpReserve {
	r := &udpReserve{ready: make(chan *net.UDPConn, 8), stop: make(chan struct{}), done: make(chan struct{})}
	go r.fill(net.UDPAddrFromAddrPort(addr))
	return r
}

func (r *udpReserve) close() {
	close(r.stop)
	<-r.done
}

func (r *udpReserve) fill(addr *net.UDPAddr) {
	defer close(r.done)
	defer func() {
		for {
			select {
			case c := <-r.ready:
				c.Close()
			default:
				return
			}
		}
	}()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		c, err := net.DialUDP("udp", nil, addr)
		if err != nil {
			return
		}
		select {
		case <-timer.C:
			c.Close()
			return
		case <-r.stop:
			c.Close()
			return
		case r.ready <- c:
			timer.Reset(time.Second)
		}
	}
}
