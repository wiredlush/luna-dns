package engine

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

func upstream(t testing.TB, network string, handler dns.HandlerFunc) config.DNS {
	t.Helper()
	started := make(chan struct{})
	server := &dns.Server{Handler: handler, Net: network, NotifyStartedFunc: func() { close(started) }}
	var err error
	var addr net.Addr
	if network == "udp" {
		server.PacketConn, err = net.ListenPacket(network, "127.0.0.1:0")
		if err == nil {
			addr = server.PacketConn.LocalAddr()
		}
	} else {
		server.Listener, err = net.Listen(network, "127.0.0.1:0")
		if err == nil {
			addr = server.Listener.Addr()
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- server.ActivateAndServe() }()
	select {
	case <-started:
	case err := <-done:
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Shutdown(); err != nil {
			t.Error(err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return config.DNS{Addr: addr.String(), Network: network}
}

func success(w dns.ResponseWriter, q *dns.Msg) {
	m := new(dns.Msg).SetReply(q)
	m.Answer = []dns.RR{addressRecord(q.Question[0].Name, "192.0.2.1")}
	w.WriteMsg(m)
}

func TestResolverOutcomes(t *testing.T) {
	for _, network := range []string{"udp", "tcp"} {
		t.Run(network, func(t *testing.T) {
			primary := upstream(t, network, func(w dns.ResponseWriter, q *dns.Msg) {
				m := new(dns.Msg).SetReply(q)
				switch q.Question[0].Name {
				case "timeout.test.":
					return
				case "empty.test.":
				case "fail.test.":
					m.Rcode = dns.RcodeServerFailure
				case "missing.test.":
					m.Rcode = dns.RcodeNameError
					m.Ns = []dns.RR{&dns.SOA{Hdr: dns.RR_Header{Name: "test.", Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: 60}, Ns: "ns.test.", Mbox: "admin.test."}}
				default:
					success(w, q)
					return
				}
				w.WriteMsg(m)
			})
			backup := upstream(t, network, success)
			e, err := NewEngine(&config.Config{Network: network, Addr: "127.0.0.1:0", Options: config.Options{AttemptMS: 100, BudgetMS: 500}})
			if err != nil {
				t.Fatal(err)
			}
			observed := make(chan QueryObservation, 1)
			e.SetQueryObserver(func(o QueryObservation) { observed <- o })
			if err = e.StartBackground(); err != nil {
				t.Fatal(err)
			}
			defer e.Stop()
			addr, _ := e.ListenAddress()
			for _, tc := range []struct {
				name                            string
				peers, rcode, answers, attempts int
			}{
				{"ok", 1, 0, 1, 1}, {"empty", 2, 0, 0, 1}, {"missing", 2, 3, 0, 1}, {"fail", 1, 2, 0, 1}, {"timeout", 1, 2, 0, 1}, {"none", 0, 2, 0, 0}, {"fail", 2, 0, 1, 2}, {"timeout", 2, 0, 1, 2},
			} {
				e.SetForwarders([]config.DNS{primary, backup}[:tc.peers])
				q := new(dns.Msg).SetQuestion(tc.name+".test.", dns.TypeA)
				m, d, err := (&dns.Client{Net: network}).Exchange(q, addr)
				if err != nil {
					t.Fatal(err)
				}
				o := <-observed
				if d > 500*time.Millisecond || m.Id != q.Id || m.Rcode != tc.rcode || len(m.Answer) != tc.answers || len(o.Attempts) != tc.attempts || o.ReplyCode != dns.RcodeToString[m.Rcode] || tc.rcode == 3 && len(m.Ns) != 1 {
					t.Fatalf("%+v: %v %+v", tc, m, o)
				}
			}
		})
	}
}

func TestConcurrentMiss(t *testing.T) {
	var calls, attempts atomic.Int32
	gate := make(chan struct{})
	peer := upstream(t, "udp", func(w dns.ResponseWriter, q *dns.Msg) { calls.Add(1); <-gate; success(w, q) })
	e, _ := NewEngine(&config.Config{DNS: []config.DNS{peer}})
	e.SetQueryObserver(func(o QueryObservation) { attempts.Add(int32(len(o.Attempts))) })
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			q := new(dns.Msg).SetQuestion("MiXeD.test.", dns.TypeA)
			q.Id = uint16(i)
			w := new(testResponseWriter)
			e.handler(w, q)
			if w.outMessage.Id != q.Id || len(w.outMessage.Answer) != 1 {
				t.Errorf("wrong reply for %d", i)
			}
		})
	}
	deadline := time.Now().Add(time.Second)
	for e.stats.CacheMisses.Load() < 100 && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	close(gate)
	wg.Wait()
	if calls.Load() != 1 || attempts.Load() != 1 || e.stats.TotalQueries.Load() != 100 || e.stats.CacheMisses.Load() != 100 {
		t.Fatal(calls.Load(), attempts.Load(), e.stats.Snapshot())
	}
}

func TestQueryLog(t *testing.T) {
	var buf bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&buf)
	for _, enabled := range []bool{false, true} {
		buf.Reset()
		e, _ := NewEngine(&config.Config{Options: config.Options{QueryLog: enabled}})
		e.SetBlocklist([]string{"*.MiXeD.test."})
		buf.Reset()
		e.handler(new(testResponseWriter), new(dns.Msg).SetQuestion("Host.mixed.TEST.", dns.TypeA))
		if bytes.Contains(buf.Bytes(), []byte("Host.mixed.TEST.")) != enabled || e.stats.BlockedQueries.Load() != 1 {
			t.Fatal(buf.String())
		}
	}
}

type discardResponseWriter struct{ testResponseWriter }

func (*discardResponseWriter) WriteMsg(*dns.Msg) error { return nil }

func BenchmarkQueryLog(b *testing.B) {
	defer log.SetOutput(log.Writer())
	log.SetOutput(io.Discard)
	for _, enabled := range []bool{false, true} {
		b.Run(fmt.Sprint(enabled), func(b *testing.B) {
			e, _ := NewEngine(&config.Config{Options: config.Options{QueryLog: enabled}})
			e.SetBlocklist([]string{"test.example"})
			q := new(dns.Msg).SetQuestion("test.example.", dns.TypeA)
			w := new(discardResponseWriter)
			for b.Loop() {
				e.handler(w, q)
			}
		})
	}
}

func BenchmarkTCPReuse(b *testing.B) {
	for _, reuse := range []bool{false, true} {
		b.Run(fmt.Sprint(reuse), func(b *testing.B) {
			var peers sync.Map
			peer := upstream(b, "tcp", func(w dns.ResponseWriter, q *dns.Msg) { peers.Store(w.RemoteAddr().String(), true); success(w, q) })
			e, _ := NewEngine(&config.Config{DNS: []config.DNS{peer}})
			defer e.pool.reset()
			q := new(dns.Msg).SetQuestion("test.example.", dns.TypeA)
			var timings []time.Duration
			attempts := 0
			for b.Loop() {
				if !reuse {
					e.pool.reset()
				}
				o := new(QueryObservation)
				start := time.Now()
				m, _ := e.resolve(q, o)
				if len(m.Answer) != 1 {
					b.Fatal(m)
				}
				attempts += len(o.Attempts)
				timings = append(timings, time.Since(start))
			}
			n := 0
			peers.Range(func(_, _ any) bool { n++; return true })
			slices.Sort(timings)
			b.ReportMetric(float64(n), "connections")
			b.ReportMetric(float64(attempts), "attempts")
			b.ReportMetric(float64(timings[len(timings)/2].Nanoseconds()), "p50-ns")
			b.ReportMetric(float64(timings[len(timings)*95/100].Nanoseconds()), "p95-ns")
		})
	}
}

func TestDistinctLimit(t *testing.T) {
	var s Stats
	for i := range 100000 {
		n := fmt.Sprint(i)
		s.TrackClient(n)
		s.TrackDomain(n)
	}
	snap := s.Snapshot()
	if snap.UniqueDomains != uint64(snap.DistinctLimit) || snap.UniqueClients != snap.UniqueDomains {
		t.Fatal(snap)
	}
}

func BenchmarkStats(b *testing.B) {
	for _, n := range []int{100, 100000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			var s Stats
			for i := range n {
				s.TrackDomain(fmt.Sprint(i))
			}
			for b.Loop() {
				s.Snapshot()
			}
		})
	}
}
