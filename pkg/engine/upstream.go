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

type peer struct {
	reserve *udpReserve
	idle    *dns.Conn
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
		if v.idle != nil {
			v.timer.Stop()
			v.idle.Close()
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
	now := time.Now()
	for _, s := range chain {
		if p.peers[s] == nil {
			p.peers[s] = new(peer)
		}
	}
	score := func(s config.DNS) time.Duration {
		v := p.peers[s]
		if now.Sub(v.last) > 30*time.Second {
			return 0
		}
		if v.failed {
			return time.Minute
		}
		return v.latency.Round(5 * time.Millisecond)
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
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	return p.exchange(ctx, s, q, gen)
}

func (p *upstreamPool) exchange(ctx context.Context, s config.DNS, q *dns.Msg, gen uint64) (*dns.Msg, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(2 * time.Second)
	}
	client := &dns.Client{Net: s.Network, Timeout: time.Until(deadline)}
	if s.Network != "tcp" {
		response, _, err := client.ExchangeContext(ctx, q, s.Addr)
		return response, err
	}
	p.mu.Lock()
	var conn *dns.Conn
	if v := p.peers[s]; v != nil && gen == p.generation && v.idle != nil {
		conn = v.idle
		v.timer.Stop()
		v.idle = nil
	}
	p.mu.Unlock()
	reused := conn != nil
	for {
		client.Timeout = time.Until(deadline)
		if ctx.Err() != nil || client.Timeout <= 0 {
			if conn != nil {
				conn.Close()
			}
			return nil, context.DeadlineExceeded
		}
		if conn == nil {
			var err error
			conn, err = client.DialContext(ctx, s.Addr)
			if err != nil {
				return nil, err
			}
		}
		response, _, err := client.ExchangeWithConnContext(ctx, q, conn)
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
	defer p.mu.Unlock()
	v := p.peers[s]
	if gen != p.generation || v == nil || v.idle != nil {
		conn.Close()
		return
	}
	v.idle = conn
	v.timer = time.AfterFunc(10*time.Second, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if v.idle == conn {
			conn.Close()
			v.idle = nil
		}
	})
}
