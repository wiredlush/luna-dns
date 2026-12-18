package engine

import (
	"sync"
	"sync/atomic"
)

const distinctLimit = 16384

type distinctSet struct {
	mu    sync.Mutex
	names map[string]struct{}
	size  atomic.Uint64
}

func (d *distinctSet) add(name string) {
	if d.size.Load() >= distinctLimit {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.names) == distinctLimit {
		return
	}
	if d.names == nil {
		d.names = make(map[string]struct{})
	}
	d.names[name] = struct{}{}
	d.size.Store(uint64(len(d.names)))
}

func (d *distinctSet) count() uint64 { return d.size.Load() }

type Stats struct {
	TotalQueries     atomic.Uint64
	BlockedQueries   atomic.Uint64
	CustomQueries    atomic.Uint64
	CacheHits        atomic.Uint64
	CacheMisses      atomic.Uint64
	clients, domains distinctSet
}

type StatsSnapshot struct {
	TotalQueries   uint64  `json:"total_queries"`
	BlockedQueries uint64  `json:"blocked_queries"`
	CustomQueries  uint64  `json:"custom_queries"`
	CacheHits      uint64  `json:"cache_hits"`
	CacheMisses    uint64  `json:"cache_misses"`
	CacheHitRate   float64 `json:"cache_hit_rate"`
	UniqueClients  uint64  `json:"unique_clients"`
	UniqueDomains  uint64  `json:"unique_domains"`
	DistinctLimit  int     `json:"distinct_limit"`
}

func (s *Stats) TrackClient(ip string)     { s.clients.add(ip) }
func (s *Stats) TrackDomain(domain string) { s.domains.add(domain) }
func (s *Stats) Snapshot() StatsSnapshot {
	clients, domains := s.clients.count(), s.domains.count()
	hits := s.CacheHits.Load()
	misses := s.CacheMisses.Load()
	var hitRate float64
	if total := hits + misses; total > 0 {
		hitRate = float64(int(float64(hits)/float64(total)*1000)) / 10
	}

	return StatsSnapshot{
		TotalQueries:   s.TotalQueries.Load(),
		BlockedQueries: s.BlockedQueries.Load(),
		CustomQueries:  s.CustomQueries.Load(),
		CacheHits:      hits,
		CacheMisses:    misses,
		CacheHitRate:   hitRate,
		UniqueClients:  clients,
		UniqueDomains:  domains,
		DistinctLimit:  distinctLimit,
	}
}
