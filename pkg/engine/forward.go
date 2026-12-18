package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/wiredlush/luna-dns/pkg/cache"
	"github.com/wiredlush/luna-dns/pkg/config"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

type flight struct {
	done     chan struct{}
	response *dns.Msg
	outcome  string
}

func (e *Engine) forward(req, reply *dns.Msg, obs *QueryObservation) {
	key, share := cache.KeyFor(req)
	key.Revision = e.revision.Load()
	if share {
		if hit, refresh := e.cache.LookupInto(key, reply); hit {
			if refresh && !e.options.DisablePrefetch {
				e.prefetch(key, req)
			}
			e.stats.CacheHits.Add(1)
			if obs != nil {
				obs.Source = SourceCache
			}
			return
		}
	}
	e.stats.CacheMisses.Add(1)
	if obs != nil {
		obs.CacheMiss = true
		obs.Source = SourceForwarded
	}
	if !share {
		answer, outcome := e.resolve(req, obs)
		finish(req, reply, obs, answer, outcome)
		return
	}

	e.flightsMu.Lock()
	if f := e.flights[key]; f != nil {
		if f.done == nil {
			f.done = make(chan struct{})
		}
		e.flightsMu.Unlock()
		<-f.done
		if obs != nil {
			obs.Source = SourceCoalesced
		}
		finish(req, reply, obs, f.response, f.outcome)
		return
	}
	f := new(flight)
	e.flights[key] = f
	e.flightsMu.Unlock()
	defer e.completeFlight(key, f)

	if hit := e.cache.Lookup(key); hit != nil {
		f.response = hit
		f.outcome = dns.RcodeToString[hit.Rcode]
		if obs != nil {
			obs.Source = SourceCoalesced
		}
	} else {
		f.response, f.outcome = e.fill(key, req, obs)
	}
	finish(req, reply, obs, f.response, f.outcome)
}

func finish(req, reply *dns.Msg, obs *QueryObservation, answer *dns.Msg, outcome string) {
	if obs != nil {
		obs.Outcome = outcome
		if outcome == "STALE" {
			obs.Source = SourceCache
		}
		if outcome == "NO_FORWARDER" {
			obs.Source = SourceOther
		}
	}
	copyReply(req, reply, answer)
}

func copyReply(req, reply, answer *dns.Msg) {
	*reply = *answer
	reply.Id = req.Id
	reply.Question = req.Question
	reply.RecursionDesired = req.RecursionDesired
	reply.CheckingDisabled = req.CheckingDisabled
}

func (e *Engine) resolve(req *dns.Msg, obs *QueryObservation) (*dns.Msg, string) {
	e.dnsMu.Lock()
	var local [4]config.DNS
	chain := e.forwardChain(local[:0])
	if len(chain) > 1 {
		e.forwardIndex = (e.forwardIndex + 1) % len(chain)
	}
	generation := e.pool.prioritize(chain)
	e.dnsMu.Unlock()

	budget := time.Now().Add(time.Duration(e.options.BudgetMS) * time.Millisecond)
	outcome := "NO_FORWARDER"
	for _, server := range chain {
		started := time.Now()
		if !started.Before(budget) {
			outcome = "TIMEOUT"
			break
		}
		deadline := started.Add(time.Duration(e.options.AttemptMS) * time.Millisecond)
		if budget.Before(deadline) {
			deadline = budget
		}
		answer, err := e.pool.exchangeUntil(server, formatMessage(req), generation, deadline)
		duration := time.Since(started)
		outcome = classify(answer, err)
		if err == nil && answer != nil && !matchesQuestion(req, answer) {
			outcome = "INVALID_RESPONSE"
		}
		retry := err != nil || outcome == "INVALID_RESPONSE" || outcome == "SERVFAIL" || outcome == "REFUSED"
		e.pool.observe(server, duration, retry, generation)
		if obs != nil {
			obs.Attempts = append(obs.Attempts, ForwarderAttempt{Address: server.Addr, Network: server.Network, Duration: duration, Outcome: outcome})
		}
		if !retry {
			return answer, outcome
		}
	}
	failure := new(dns.Msg).SetRcode(req, dns.RcodeServerFailure)
	failure.RecursionAvailable = true
	return failure, outcome
}

func matchesQuestion(req, answer *dns.Msg) bool {
	if len(answer.Question) != 1 || req.Opcode != answer.Opcode {
		return false
	}
	q, r := req.Question[0], answer.Question[0]
	return q.Qtype == r.Qtype && q.Qclass == r.Qclass && strings.EqualFold(q.Name, r.Name)
}

func classify(response *dns.Msg, err error) string {
	if err != nil {
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout() {
			return "TIMEOUT"
		}
		return "NETWORK_ERROR"
	}
	if response == nil || !response.Response {
		return "INVALID_RESPONSE"
	}
	if name := dns.RcodeToString[response.Rcode]; name != "" {
		return name
	}
	return fmt.Sprintf("RCODE_%d", response.Rcode)
}

func (e *Engine) forwardChain(dst []config.DNS) []config.DNS {
	start := e.forwardIndex
	if start >= len(e.dns) {
		start = 0
	}
	dst = slices.Grow(dst, len(e.dns))
	dst = append(dst, e.dns[start:]...)
	return append(dst, e.dns[:start]...)
}

func formatMessage(original *dns.Msg) *dns.Msg {
	msg := *original
	msg.Id = dns.Id()
	msg.RecursionDesired = true
	return &msg
}
