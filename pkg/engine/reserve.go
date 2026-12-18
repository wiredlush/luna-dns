package engine

import (
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

const (
	udpLifetime       = time.Second
	udpMaxUses        = 16
	udpMinPorts       = 16
	udpMaxIdlePerPeer = 64
	udpMaxIdle        = 128
)

type udpSocket struct {
	conn    *net.UDPConn
	expires time.Time
	ids     [udpMaxUses]uint16
	uses    int
}

type udpReserve struct {
	mu     sync.Mutex
	idle   []*udpSocket
	limit  int
	timer  *time.Timer
	closed bool
}

func (p *upstreamPool) datagram(s config.DNS, addr netip.AddrPort, q *dns.Msg, gen uint64, deadline time.Time) (*dns.Msg, error) {
	p.mu.Lock()
	var reserve *udpReserve
	if v := p.peers[s]; gen == p.generation && v != nil && len(p.peers) <= udpMaxIdle/udpMinPorts {
		if v.reserve == nil {
			v.reserve = &udpReserve{limit: min(udpMaxIdlePerPeer, udpMaxIdle/len(p.peers))}
		}
		reserve = v.reserve
	}
	p.mu.Unlock()

	var socket *udpSocket
	if reserve != nil {
		socket = reserve.take(q.Id)
	}
	if socket == nil {
		conn, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(addr))
		if err != nil {
			return nil, err
		}
		socket = &udpSocket{conn: conn, expires: time.Now().Add(udpLifetime)}
	}
	socket.ids[socket.uses] = q.Id
	socket.uses++
	reply, err := dns.ExchangeUDP(socket.conn, q, deadline)
	if err == nil && reserve != nil && reply.Response && len(q.Question) == 1 && matchesQuestion(q, reply) {
		reserve.put(socket)
	} else {
		socket.conn.Close()
	}
	return reply, err
}

func (r *udpReserve) take(id uint16) *udpSocket {
	draw := int(dns.Id())
	r.mu.Lock()
	n := len(r.idle)
	eligible := n - 1
	i := draw * max(eligible, udpMinPorts) >> 16
	if i >= eligible {
		r.mu.Unlock()
		return nil
	}
	s := r.idle[i]
	if slices.Contains(s.ids[:s.uses], id) {
		r.mu.Unlock()
		return nil
	}
	r.idle[i] = r.idle[n-1]
	r.idle[n-1] = nil
	r.idle = r.idle[:n-1]
	r.mu.Unlock()
	if !time.Now().Before(s.expires) {
		s.conn.Close()
		return nil
	}
	return s
}

func (r *udpReserve) put(s *udpSocket) {
	r.mu.Lock()
	if r.closed || s.uses >= udpMaxUses || len(r.idle) >= r.limit || !time.Now().Before(s.expires) {
		r.mu.Unlock()
		s.conn.Close()
		return
	}
	r.idle = append(r.idle, s)
	if r.timer == nil {
		r.timer = time.AfterFunc(udpLifetime, r.sweep)
	}
	r.mu.Unlock()
}

func (r *udpReserve) sweep() {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	r.idle = slices.DeleteFunc(r.idle, func(s *udpSocket) bool {
		if now.Before(s.expires) {
			return false
		}
		s.conn.Close()
		return true
	})
	if len(r.idle) == 0 {
		r.timer = nil
	} else {
		r.timer.Reset(udpLifetime)
	}
}

func (r *udpReserve) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.timer != nil {
		r.timer.Stop()
	}
	for _, s := range r.idle {
		s.conn.Close()
	}
	r.idle = nil
}
