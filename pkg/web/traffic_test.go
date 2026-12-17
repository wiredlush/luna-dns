//go:build web

package web

import (
	"testing"
	"time"

	"github.com/wiredlush/luna-dns/pkg/engine"
)

func TestTrafficWindowsAndForwarderAttempts(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 5, 0, 0, time.UTC)
	monitor := &trafficMonitor{started: now.Add(-49 * time.Hour), retention: 15 * time.Minute}
	monitor.record(engine.QueryObservation{
		Time: now.Add(-25 * time.Hour), Domain: "old.example.", Source: engine.SourceLocal, Outcome: "NOERROR",
	})
	monitor.record(engine.QueryObservation{
		Time: now.Add(-time.Minute), Client: "192.0.2.12", Domain: "EXAMPLE.COM.",
		Type: "A", Source: engine.SourceForwarded, CacheMiss: true, Outcome: "NOERROR", Duration: 12 * time.Millisecond,
		Attempts: []engine.ForwarderAttempt{
			{Address: "192.0.2.53:53", Network: "udp", Outcome: "TIMEOUT", Duration: 10 * time.Millisecond},
			{Address: "192.0.2.54:53", Network: "udp", Outcome: "NOERROR", Duration: 2 * time.Millisecond},
		},
	})
	monitor.record(engine.QueryObservation{
		Time: now, Client: "192.0.2.12", Domain: "blocked.example.",
		Type: "A", Source: engine.SourceBlocked, Outcome: "NOERROR",
	})

	snapshot := monitor.snapshot(now)
	if len(snapshot.Series) != trafficDay || len(snapshot.Previous) != trafficDay ||
		snapshot.Total != 2 || snapshot.PreviousTotal != 1 || snapshot.Blocked != 1 ||
		snapshot.Errors != 0 || snapshot.ActiveClients != 1 || snapshot.Peak != 2 || snapshot.CacheMisses != 1 {
		t.Fatalf("unexpected traffic summary: total=%d previous=%d blocked=%d errors=%d clients=%d peak=%d misses=%d",
			snapshot.Total, snapshot.PreviousTotal, snapshot.Blocked, snapshot.Errors, snapshot.ActiveClients, snapshot.Peak, snapshot.CacheMisses)
	}
	if len(snapshot.Forwarders) != 2 || snapshot.Forwarders[0].Timeouts != 1 || snapshot.Forwarders[1].Errors != 0 {
		t.Fatalf("unexpected upstream stats: %+v", snapshot.Forwarders)
	}
	if got := snapshot.Rankings["subnets"]; len(got) != 1 || got[0].Name != "192.0.2.0/24" || got[0].Count != 2 {
		t.Fatalf("unexpected subnet counts: %v", got)
	}
	if got := monitor.snapshot(now.Add(49 * time.Hour)); got.Total != 0 || got.PreviousTotal != 0 {
		t.Fatalf("stale buckets appeared in new windows: %d / %d", got.Total, got.PreviousTotal)
	}
}

func TestRecentQueriesFilterExpireAndDisable(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 5, 0, 0, time.UTC)
	monitor := &trafficMonitor{started: now, retention: 15 * time.Minute}
	monitor.record(engine.QueryObservation{
		Time: now, Client: "2001:db8::1", Domain: "EXAMPLE.COM.", Type: "AAAA",
		Source: engine.SourceForwarded, Outcome: "SERVFAIL", ReplyCode: "NOERROR",
	})
	monitor.record(engine.QueryObservation{
		Time: now.Add(time.Second), Client: "2001:db8::2", Domain: "other.example.",
		Type: "A", Source: engine.SourceForwarded, Outcome: "NXDOMAIN",
	})
	matches := monitor.recentQueries(now.Add(time.Second), queryFilter{
		client: "2001:db8::/64", domain: "example.com", kind: "AAAA", outcome: "errors",
		at: trafficTime(trafficSlot(now)),
	})
	if len(matches) != 1 || matches[0].Outcome != "SERVFAIL" || matches[0].ReplyCode != "NOERROR" {
		t.Fatalf("unexpected query matches: %+v", matches)
	}
	if got := monitor.recentQueries(now.Add(16*time.Minute), queryFilter{}); len(got) != 0 {
		t.Fatalf("found %d expired queries", len(got))
	}
	disabled := &trafficMonitor{started: now}
	disabled.record(engine.QueryObservation{Time: now, Source: engine.SourceCache, Outcome: "NOERROR"})
	if disabled.nextID != 0 || disabled.snapshot(now).CacheHits != 1 {
		t.Fatal("disabling query details should preserve aggregate metrics")
	}
}
