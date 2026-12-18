package web

import (
	"fmt"
	"io"
	"log"
	"slices"
	"sync"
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
				e, err := engine.NewEngine(&config.Config{Network: "udp", Addr: "127.0.0.1:0", Hosts: []config.Host{{Host: "local.example", IP: "192.0.2.1"}}})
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
							q.Id++
							start := time.Now()
							m, _, err := client.ExchangeWithConn(q, conn)
							ns := time.Since(start).Nanoseconds()
							if err != nil || m.Id != q.Id || m.Rcode != dns.RcodeSuccess || len(m.Answer) != 1 {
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
			})
		}
	}
}
