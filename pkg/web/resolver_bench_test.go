package web

import (
	"fmt"
	"io"
	"log"
	"net"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
	"github.com/wiredlush/luna-dns/pkg/engine"
)

func BenchmarkResolverUDP(b *testing.B) {
	defer log.SetOutput(log.Writer())
	log.SetOutput(io.Discard)
	for _, clients := range []int{1, 10, 100} {
		for _, monitor := range []bool{false, true} {
			b.Run(fmt.Sprintf("clients-%d/traffic-%t", clients, monitor), func(b *testing.B) {
				benchmarkResolver(b, clients, monitor, "")
			})
		}
	}
}

func BenchmarkForwarding(b *testing.B) {
	defer log.SetOutput(log.Writer())
	log.SetOutput(io.Discard)
	for _, network := range []string{"udp", "tcp"} {
		for _, clients := range []int{1, 10, 100} {
			b.Run(fmt.Sprintf("%s/clients-%d", network, clients), func(b *testing.B) {
				benchmarkResolver(b, clients, true, network)
			})
		}
	}
}

type benchmarkPacketConn struct{ net.PacketConn }

func benchmarkResolver(b *testing.B, clients int, monitor bool, network string) {
	cfg := &config.Config{Network: "udp", Addr: "127.0.0.1:0", Hosts: []config.Host{{Host: "local.example", IP: "192.0.2.1"}}}
	var attempts atomic.Int64
	if network != "" {
		cfg.Addr = "0.0.0.0:0"
		ready := make(chan struct{})
		server := &dns.Server{Net: network, Addr: "127.0.0.1:0", NotifyStartedFunc: func() { close(ready) }, Handler: func(w dns.ResponseWriter, q *dns.Msg) {
			attempts.Add(1)
			m := new(dns.Msg).SetReply(q)
			m.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 300}, A: net.IPv4(192, 0, 2, 1)}}
			if err := w.WriteMsg(m); err != nil {
				b.Error(err)
			}
		}}
		done := make(chan error, 1)
		start := server.ListenAndServe
		if network == "udp" {
			packet, err := net.ListenPacket(network, server.Addr)
			if err != nil {
				b.Fatal(err)
			}
			server.PacketConn = benchmarkPacketConn{packet}
			start = server.ActivateAndServe
		}
		go func() { done <- start() }()
		select {
		case <-ready:
		case err := <-done:
			b.Fatal(err)
		}
		defer server.Shutdown()
		var addr net.Addr
		if network == "udp" {
			addr = server.PacketConn.LocalAddr()
		} else {
			addr = server.Listener.Addr()
		}
		cfg.DNS = []config.DNS{{Network: network, Addr: addr.String()}}
	}
	e, err := engine.NewEngine(cfg)
	if err != nil {
		b.Fatal(err)
	}
	if monitor {
		m := &trafficMonitor{started: time.Now(), retention: 15 * time.Minute}
		e.SetQueryObserver(m.record)
	}
	if err = e.StartBackground(); err != nil {
		b.Fatal(err)
	}
	defer e.Stop()
	addr, _ := e.ListenAddress()
	if network != "" {
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			b.Fatal(err)
		}
		addr = net.JoinHostPort("127.0.0.1", port)
	}
	client := &dns.Client{Net: "udp"}
	conns := make([]*dns.Conn, clients)
	for i := range conns {
		conns[i], err = client.Dial(addr)
		if err != nil {
			b.Fatal(err)
		}
		defer conns[i].Close()
	}
	samples := make([][]int64, clients)
	for i := range samples {
		samples[i] = make([]int64, 0, min(65536/clients, b.N/clients+1))
	}
	var wg sync.WaitGroup
	b.ResetTimer()
	for i, conn := range conns {
		wg.Go(func() {
			q := new(dns.Msg).SetQuestion("local.example.", dns.TypeA)
			values := samples[i]
			for j := i; j < b.N; j += clients {
				if network != "" {
					q.Question[0].Name = strconv.Itoa(j) + ".example."
				}
				q.Id++
				start := time.Now()
				m, _, err := client.ExchangeWithConn(q, conn)
				ns := time.Since(start).Nanoseconds()
				if err != nil || !validBenchmarkReply(q, m) {
					b.Errorf("invalid reply: %v %v", m, err)
					return
				}
				if len(values) < cap(values) {
					values = append(values, ns)
				} else {
					values[(j/clients)%cap(values)] = ns
				}
			}
			samples[i] = values
		})
	}
	wg.Wait()
	b.StopTimer()
	if b.Failed() {
		return
	}
	times := slices.Concat(samples...)
	slices.Sort(times)
	for _, p := range []int{50, 95, 99} {
		b.ReportMetric(float64(times[len(times)*p/100])/1000, fmt.Sprintf("p%d-us", p))
	}
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "queries/s")
	if network != "" && attempts.Load() != int64(b.N) {
		b.Fatalf("got %d upstream requests for %d queries", attempts.Load(), b.N)
	}
}

func validBenchmarkReply(q, m *dns.Msg) bool {
	if m == nil || !m.Response || m.Id != q.Id || m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1 || len(m.Question) != 1 || m.Question[0] != q.Question[0] {
		return false
	}
	a, ok := m.Answer[0].(*dns.A)
	return ok && a.A.Equal(net.IPv4(192, 0, 2, 1))
}
