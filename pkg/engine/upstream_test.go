package engine

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

func BenchmarkUDPExchange(b *testing.B) {
	peer := upstream(b, "udp", success)
	client := &dns.Client{Net: "udp", Timeout: time.Second}
	q := new(dns.Msg).SetQuestion("benchmark.test.", dns.TypeA)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	deadline, _ := ctx.Deadline()
	bench := func(name string, exchange func() (*dns.Msg, error)) {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				q.Id = dns.Id()
				m, err := exchange()
				if err != nil || m.Id != q.Id || len(m.Answer) != 1 {
					b.Fatal(m, err)
				}
			}
		})
	}
	bench("fresh", func() (*dns.Msg, error) {
		c := dns.Client{Net: "udp", Timeout: time.Until(deadline)}
		m, _, err := c.ExchangeContext(ctx, q, peer.Addr)
		return m, err
	})
	conn, err := client.DialContext(ctx, peer.Addr)
	if err != nil {
		b.Fatal(err)
	}
	defer conn.Close()
	bench("fixed-port", func() (*dns.Msg, error) {
		m, _, err := client.ExchangeWithConnContext(ctx, q, conn)
		return m, err
	})
	remote, err := net.ResolveUDPAddr("udp", peer.Addr)
	if err != nil {
		b.Fatal(err)
	}
	bench("dial-udp-client", func() (*dns.Msg, error) {
		c, err := net.DialUDP("udp", nil, remote)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		m, _, err := client.ExchangeWithConnContext(ctx, q, &dns.Conn{Conn: c})
		return m, err
	})
	var pool upstreamPool
	gen := pool.prioritize([]config.DNS{peer})
	defer pool.reset()
	bench("resolver", func() (*dns.Msg, error) { return pool.exchangeUntil(peer, q, gen, deadline) })
}

func TestUDPTransport(t *testing.T) {
	peer := upstream(t, "udp", func(w dns.ResponseWriter, q *dns.Msg) {
		if q.Question[0].Name == "wrong.test." {
			q.Question[0].Name = "unrelated.test."
			success(w, q)
			return
		}
		m := new(dns.Msg).SetReply(q)
		m.Id++
		w.WriteMsg(m)
		success(w, q)
	})
	var pool upstreamPool
	gen := pool.prioritize([]config.DNS{peer})
	defer pool.reset()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			q := new(dns.Msg).SetQuestion("test.example.", dns.TypeA)
			q.Id = uint16(i)
			m, err := pool.exchangeUntil(peer, q, gen, deadline)
			if err != nil || m.Id != q.Id || len(m.Answer) != 1 {
				t.Errorf("query %d: %v %v", i, m, err)
			}
		})
	}
	pool.reset()
	wg.Wait()
	e, err := NewEngine(&config.Config{DNS: []config.DNS{peer}})
	if err != nil {
		t.Fatal(err)
	}
	q := new(dns.Msg).SetQuestion("wrong.test.", dns.TypeA)
	if m, outcome := e.resolve(q, nil); m.Rcode != dns.RcodeServerFailure || outcome != "INVALID_RESPONSE" {
		t.Fatal(m, outcome)
	}
	cancel()
	if _, _, err := (&dns.Client{Net: peer.Network}).ExchangeContext(ctx, q, peer.Addr); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestUpstreamPriority(t *testing.T) {
	var pool upstreamPool
	defer pool.reset()
	slow := config.DNS{Network: "udp", Addr: "192.0.2.1:53"}
	fast := config.DNS{Network: "udp", Addr: "192.0.2.2:53"}
	chain := []config.DNS{slow, fast}
	gen := pool.prioritize(chain)
	pool.observe(slow, 2*time.Millisecond, false, gen)
	pool.observe(fast, 300*time.Microsecond, false, gen)
	pool.prioritize(chain)
	if chain[0] != fast {
		t.Fatal("slower server preferred")
	}
	pool.observe(fast, 300*time.Microsecond, true, gen)
	pool.prioritize(chain)
	if chain[0] != slow {
		t.Fatal("failed server preferred")
	}
	pool.observe(fast, 1900*time.Microsecond, false, gen)
	pool.prioritize(chain)
	if chain[0] != slow {
		t.Fatal("rotation changed for similar latencies")
	}
}

func TestConcurrentTCPReuse(t *testing.T) {
	const clients = 4
	arrived := make(chan string, clients)
	resume := make(chan struct{})
	server := upstream(t, "tcp", func(w dns.ResponseWriter, q *dns.Msg) {
		arrived <- w.RemoteAddr().String()
		<-resume
		success(w, q)
	})
	var wg sync.WaitGroup
	defer wg.Wait()
	defer close(resume)
	var pool upstreamPool
	defer pool.reset()
	gen := pool.prioritize([]config.DNS{server})
	seen := make(map[string]bool)
	for range 2 {
		deadline := time.Now().Add(3 * time.Second)
		for i := range clients {
			wg.Go(func() {
				q := new(dns.Msg).SetQuestion("reuse.test.", dns.TypeA)
				q.Id = uint16(i)
				m, err := pool.exchangeUntil(server, q, gen, deadline)
				if err != nil || m.Id != q.Id || len(m.Answer) != 1 {
					t.Errorf("query %d: %v %v", i, m, err)
				}
			})
		}
		for range clients {
			select {
			case addr := <-arrived:
				seen[addr] = true
			case <-time.After(time.Until(deadline)):
				t.Fatal("parallel requests did not reach upstream")
			}
		}
		for range clients {
			resume <- struct{}{}
		}
		wg.Wait()
	}
	if len(seen) != clients {
		t.Fatalf("used %d connections for %d clients", len(seen), clients)
	}
}

func TestTCPPoolLifetime(t *testing.T) {
	var pool upstreamPool
	defer pool.reset()
	server := config.DNS{Network: "tcp", Addr: "127.0.0.1:53"}
	gen := pool.prioritize([]config.DNS{server})
	release := func() net.Conn {
		a, b := net.Pipe()
		t.Cleanup(func() { b.Close() })
		pool.release(server, &dns.Conn{Conn: a}, gen)
		return b
	}
	closed := func(c net.Conn) {
		t.Helper()
		c.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := c.Read(make([]byte, 1)); err != io.EOF {
			t.Fatalf("expected closed connection, got %v", err)
		}
	}
	first := release()
	var last net.Conn
	for range maxIdleTCP - 1 {
		last = release()
	}
	closed(release())
	pool.mu.Lock()
	v := pool.peers[server]
	v.idle[0].expires = time.Now().Add(-time.Second)
	pool.mu.Unlock()
	pool.expire(v, gen)
	closed(first)
	pool.mu.Lock()
	count := len(v.idle)
	pool.mu.Unlock()
	if count != maxIdleTCP-1 {
		t.Fatal(count)
	}
	pool.reset()
	closed(last)
	pool.prioritize([]config.DNS{server})
	closed(release())
}

func TestUDPDatagramLimits(t *testing.T) {
	peer := upstream(t, "udp", func(w dns.ResponseWriter, q *dns.Msg) {
		m := new(dns.Msg).SetReply(q)
		m.Answer = []dns.RR{&dns.TXT{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 30}, Txt: []string{strings.Repeat("x", 240), strings.Repeat("y", 240), strings.Repeat("z", 80)}}}
		w.WriteMsg(m)
	})
	var p upstreamPool
	q := new(dns.Msg).SetQuestion("large.test.", dns.TypeTXT)
	deadline := time.Now().Add(time.Second)
	if m, err := p.exchangeUntil(peer, q, 0, deadline); err != dns.ErrBuf || m != nil {
		t.Fatalf("oversized plain UDP reply: %v %v", m, err)
	}
	q.SetEdns0(1232, false)
	if m, err := p.exchangeUntil(peer, q, 0, deadline); err != nil || len(m.Answer) != 1 || m.Len() <= dns.MinMsgSize {
		t.Fatalf("EDNS reply: %v %v", m, err)
	}
}
