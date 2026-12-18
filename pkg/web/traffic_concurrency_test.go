package web

import (
	"fmt"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
	"github.com/wiredlush/luna-dns/pkg/engine"
)

func TestConcurrentSnapshots(t *testing.T) {
	m := &trafficMonitor{started: time.Now()}
	now := m.started.Truncate(trafficInterval)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for j := range 1000 {
				m.record(engine.QueryObservation{Time: now.Add(-time.Duration(i) * trafficInterval), Domain: strconv.Itoa(j), Source: engine.SourceCoalesced, Outcome: "NOERROR"})
			}
		})
	}
	for range 20 {
		m.snapshot(now)
	}
	wg.Wait()
	s := m.publishedSnapshot(now)
	if s.Total != 4000 || s.Series[trafficDay-1].Coalesced != 1000 || !s.RankingsLimited {
		t.Fatal(s.Total, s.RankingsLimited)
	}
	m.record(engine.QueryObservation{Time: now, Outcome: "NOERROR"})
	if m.publishedSnapshot(now).Total != 4000 || m.publishedSnapshot(now.Add(time.Second)).Total != 4001 {
		t.Fatal("snapshot lifetime")
	}
	if m.snapshot(now.Add(48*time.Hour)).PreviousTotal != 0 {
		t.Fatal("expired slots")
	}
}

func BenchmarkTraffic(b *testing.B) {
	m := &trafficMonitor{started: time.Now().Add(-24 * time.Hour)}
	now := time.Now()
	for i := range 100000 {
		m.record(engine.QueryObservation{Time: now.Add(-time.Duration(i%trafficDay) * trafficInterval), Domain: strconv.Itoa(i), Outcome: "NOERROR"})
	}
	b.Run("snapshot", func(b *testing.B) {
		for b.Loop() {
			m.snapshot(now)
		}
	})
	b.Run("published", func(b *testing.B) {
		for b.Loop() {
			m.publishedSnapshot(now)
		}
	})
	for _, n := range []int{0, 8} {
		b.Run(fmt.Sprintf("dashboards-%d", n), func(b *testing.B) {
			e, err := engine.NewEngine(&config.Config{Network: "udp", Addr: "127.0.0.1:0", Hosts: []config.Host{{Host: "test.example", IP: "192.0.2.1"}}})
			if err != nil {
				b.Fatal(err)
			}
			e.SetQueryObserver(m.record)
			if err = e.StartBackground(); err != nil {
				b.Fatal(err)
			}
			defer e.Stop()
			addr, _ := e.ListenAddress()
			q := new(dns.Msg).SetQuestion("test.example.", dns.TypeA)
			client := new(dns.Client)
			done := make(chan struct{})
			var wg sync.WaitGroup
			for range n {
				wg.Go(func() {
					tick := time.NewTicker(100 * time.Millisecond)
					defer tick.Stop()
					for {
						m.publishedSnapshot(time.Now())
						select {
						case <-done:
							return
						case <-tick.C:
						}
					}
				})
			}
			defer func() { close(done); wg.Wait() }()
			var times []int64
			for b.Loop() {
				_, elapsed, err := client.Exchange(q, addr)
				if err != nil {
					b.Fatal(err)
				}
				times = append(times, elapsed.Nanoseconds())
			}
			slices.Sort(times)
			b.ReportMetric(float64(times[len(times)*95/100]), "p95-ns")
		})
	}
}
