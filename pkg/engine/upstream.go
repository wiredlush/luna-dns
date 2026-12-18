package engine

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

type upstreamPool struct {
	mu         sync.Mutex
	generation uint64
	peers      map[config.DNS]*peer
}

const maxIdleTCP = 16
const tcpIdleTimeout = 10 * time.Second

type idleTCP struct {
	conn    *dns.Conn
	expires time.Time
}

type peer struct {
	reserve *udpReserve
	idle    []idleTCP
	timer   *time.Timer
	latency time.Duration
	last    time.Time
	failed  bool
}

func (p *upstreamPool) reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.generation++
	for _, v := range p.peers {
		if v.reserve != nil {
			v.reserve.close()
		}
		if v.timer != nil {
			v.timer.Stop()
		}
		for _, item := range v.idle {
			item.conn.Close()
		}
	}
	p.peers = nil
}

func (p *upstreamPool) prioritize(chain []config.DNS) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.peers == nil {
		p.peers = make(map[config.DNS]*peer)
	}
	for _, s := range chain {
		if p.peers[s] == nil {
			p.peers[s] = new(peer)
		}
	}
	if len(chain) < 2 {
		return p.generation
	}
	now := time.Now()
	score := func(s config.DNS) time.Duration {
		v := p.peers[s]
		if now.Sub(v.last) > 30*time.Second {
			return 0
		}
		if v.failed {
			return time.Minute
		}
		return v.latency.Round(time.Millisecond)
	}
	slices.SortStableFunc(chain, func(a, b config.DNS) int { return cmp.Compare(score(a), score(b)) })
	return p.generation
}

func (p *upstreamPool) observe(server config.DNS, d time.Duration, failed bool, gen uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if gen != p.generation {
		return
	}
	v := p.peers[server]
	if v.latency == 0 || v.failed {
		v.latency = d
	} else {
		v.latency = (3*v.latency + d) / 4
	}
	v.failed = failed
	v.last = time.Now()
}

func (p *upstreamPool) exchangeUntil(s config.DNS, q *dns.Msg, gen uint64, deadline time.Time) (*dns.Msg, error) {
	if s.Network == "udp" {
		if addr, err := netip.ParseAddrPort(s.Addr); err == nil {
			return p.datagram(s, addr, q, gen, deadline)
		}
	}
	if s.Network != "tcp" {
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		defer cancel()
		client := dns.Client{Net: s.Network, Timeout: time.Until(deadline)}
		response, _, err := client.ExchangeContext(ctx, q, s.Addr)
		return response, err
	}
	return p.exchangeTCP(s, q, gen, deadline)
}

func (p *upstreamPool) exchangeTCP(s config.DNS, q *dns.Msg, gen uint64, deadline time.Time) (*dns.Msg, error) {
	p.mu.Lock()
	var conn *dns.Conn
	if v := p.peers[s]; v != nil && gen == p.generation && len(v.idle) != 0 {
		last := len(v.idle) - 1
		conn = v.idle[last].conn
		v.idle[last] = idleTCP{}
		v.idle = v.idle[:last]
	}
	p.mu.Unlock()
	reused := conn != nil
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if conn != nil {
				conn.Close()
			}
			return nil, context.DeadlineExceeded
		}
		if conn == nil {
			var err error
			client := dns.Client{Net: "tcp", Timeout: remaining}
			conn, err = client.Dial(s.Addr)
			if err != nil {
				return nil, err
			}
		}
		response, err := conn.ExchangeUntil(q, deadline)
		if err == nil {
			p.release(s, conn, gen)
			return response, nil
		}
		conn.Close()
		if !reused {
			return nil, err
		}
		conn = nil
		reused = false
	}
}

func (p *upstreamPool) release(s config.DNS, conn *dns.Conn, gen uint64) {
	p.mu.Lock()
	v := p.peers[s]
	if gen != p.generation || v == nil || len(v.idle) >= maxIdleTCP {
		p.mu.Unlock()
		conn.Close()
		return
	}
	v.idle = append(v.idle, idleTCP{conn, time.Now().Add(tcpIdleTimeout)})
	if v.timer == nil {
		v.timer = time.AfterFunc(tcpIdleTimeout, func() { p.expire(v, gen) })
	}
	p.mu.Unlock()
}

func (p *upstreamPool) expire(v *peer, gen uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if gen != p.generation {
		return
	}
	now := time.Now()
	n := 0
	for n < len(v.idle) && !now.Before(v.idle[n].expires) {
		v.idle[n].conn.Close()
		n++
	}
	v.idle = slices.Delete(v.idle, 0, n)
	if len(v.idle) == 0 {
		v.timer = nil
	} else {
		v.timer.Reset(time.Until(v.idle[0].expires))
	}
}
