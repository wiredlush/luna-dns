package engine

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/wiredlush/luna-dns/pkg/cache"
	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

func TestPrefetchLifecycle(t *testing.T) {
	var attempts atomic.Int32
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	peer := upstream(t, "udp", func(w dns.ResponseWriter, q *dns.Msg) {
		attempts.Add(1)
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		success(w, q)
	})
	e, err := NewEngine(&config.Config{Addr: "127.0.0.1:0", Network: "udp", DNS: []config.DNS{peer}})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.StartBackground(); err != nil {
		t.Fatal(err)
	}
	q := new(dns.Msg).SetQuestion("popular.test.", dns.TypeA)
	k, _ := cache.KeyFor(q)
	e.prefetch(k, q)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		close(release)
		e.Stop()
		t.Fatal("no refresh")
	}
	for range 20 {
		e.prefetch(k, q)
	}
	q.Question[0].Name = "changed.test."
	close(release)
	if err = e.Stop(); err != nil {
		t.Fatal(err)
	}
	hit := e.cache.Lookup(k)
	if attempts.Load() != 1 || hit == nil || hit.Question[0].Name != "popular.test." || len(e.flights) != 0 {
		t.Fatal(attempts.Load(), hit)
	}
}

func TestServeStaleOnTransportFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, err := NewEngine(&config.Config{DNS: []config.DNS{{Addr: "127.0.0.1", Network: "udp"}}, Options: config.Options{StaleTTL: 30}})
		if err != nil {
			t.Fatal(err)
		}
		q := new(dns.Msg).SetQuestion("expired.test.", dns.TypeA)
		k, _ := cache.KeyFor(q)
		answer := new(dns.Msg).SetReply(q)
		answer.Answer = []dns.RR{addressRecord(q.Question[0].Name, "192.0.2.1")}
		answer.Answer[0].Header().Ttl = 1
		e.cache.Store(k, answer)
		time.Sleep(2 * time.Second)
		obs := new(QueryObservation)
		reply := new(dns.Msg).SetReply(q)
		e.forward(q, reply, obs)
		if obs.Outcome != "STALE" || len(reply.Answer) != 1 || reply.Answer[0].Header().Ttl != 0 || reply.AuthenticatedData {
			t.Fatal(obs, reply)
		}
		denied := &QueryObservation{Attempts: []ForwarderAttempt{{Outcome: "REFUSED"}}}
		if _, outcome := e.fill(k, q, denied); outcome == "STALE" {
			t.Fatal("masked explicit refusal")
		}
		time.Sleep(30 * time.Second)
		e.forward(q, reply, new(QueryObservation))
		if reply.Rcode != dns.RcodeServerFailure || len(reply.Answer) != 0 {
			t.Fatal(reply)
		}
	})
}

func TestNegativeHitRestoresQuestion(t *testing.T) {
	var attempts atomic.Int32
	peer := upstream(t, "udp", func(w dns.ResponseWriter, q *dns.Msg) {
		attempts.Add(1)
		m := new(dns.Msg).SetRcode(q, dns.RcodeNameError)
		m.Ns = []dns.RR{&dns.SOA{Hdr: dns.RR_Header{Name: "test.", Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: 60}, Ns: "ns.test.", Mbox: "admin.test.", Minttl: 30}}
		w.WriteMsg(m)
	})
	e, _ := NewEngine(&config.Config{DNS: []config.DNS{peer}})
	for i, name := range []string{"missing.test.", "MiSSinG.test."} {
		w := new(testResponseWriter)
		q := new(dns.Msg).SetQuestion(name, dns.TypeA)
		q.Id = uint16(i)
		e.handler(w, q)
		m := w.outMessage
		if m.Rcode != dns.RcodeNameError || m.Id != q.Id || m.Question[0] != q.Question[0] || len(m.Ns) != 1 {
			t.Fatal(m)
		}
	}
	if attempts.Load() != 1 || e.Stats().CacheHits != 1 {
		t.Fatal(e.Stats())
	}
}
