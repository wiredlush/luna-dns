package engine

import (
	"github.com/wiredlush/luna-dns/pkg/cache"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

func (e *Engine) fill(key cache.Key, req *dns.Msg, obs *QueryObservation) (*dns.Msg, string) {
	if e.options.StaleTTL > 0 && obs == nil {
		obs = &QueryObservation{}
	}
	answer, outcome := e.resolve(req, obs)
	if key.Revision != e.revision.Load() {
		return answer, outcome
	}
	if e.options.StaleTTL > 0 && (outcome == "TIMEOUT" || outcome == "NETWORK_ERROR") {
		for _, attempt := range obs.Attempts {
			if attempt.Outcome != "TIMEOUT" && attempt.Outcome != "NETWORK_ERROR" {
				return answer, outcome
			}
		}
		if stale := e.cache.LookupStale(key); stale != nil {
			return stale, "STALE"
		}
	}
	e.cache.Store(key, answer)
	return answer, outcome
}

func (e *Engine) prefetch(key cache.Key, req *dns.Msg) {
	e.life.Lock()
	r := e.run
	if r == nil || r.stopping || r.started.IsZero() {
		e.life.Unlock()
		return
	}
	select {
	case r.refreshSlots <- struct{}{}:
	default:
		e.life.Unlock()
		return
	}
	e.flightsMu.Lock()
	if e.flights[key] != nil {
		e.flightsMu.Unlock()
		<-r.refreshSlots
		e.life.Unlock()
		return
	}
	f := new(flight)
	e.flights[key] = f
	e.flightsMu.Unlock()
	q := req.Copy()
	r.refreshes.Go(func() {
		defer func() { <-r.refreshSlots }()
		defer e.completeFlight(key, f)
		f.response, f.outcome = e.fill(key, q, nil)
	})
	e.life.Unlock()
}

func (e *Engine) completeFlight(key cache.Key, f *flight) {
	e.flightsMu.Lock()
	delete(e.flights, key)
	if f.done != nil {
		close(f.done)
	}
	e.flightsMu.Unlock()
}
