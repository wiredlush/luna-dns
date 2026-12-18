package web

import (
	"cmp"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/wiredlush/luna-dns/pkg/engine"
)

const (
	trafficInterval = 10 * time.Minute
	trafficDay      = 144
	recentLimit     = 1024
	rankLimit       = 256
)

var latencyBounds = [...]float64{0.25, 0.5, 1, 2, 4, 8, 16, 25, 50, 75, 100, 150, 200, 300, 500, 750, 1000, 1500, 2000, 3000, 5000, 10000, 30000}

type latencyHistogram struct {
	counts [len(latencyBounds) + 1]uint64
	max    float64
	total  uint64
}

func (h *latencyHistogram) add(duration time.Duration) {
	ms := float64(duration) / float64(time.Millisecond)
	idx, _ := slices.BinarySearch(latencyBounds[:], ms)
	h.counts[idx]++
	h.total++
	h.max = max(h.max, ms)
}

func (h *latencyHistogram) merge(other latencyHistogram) {
	for i, count := range other.counts {
		h.counts[i] += count
	}
	h.total += other.total
	h.max = max(h.max, other.max)
}

func (h latencyHistogram) percentile(percent uint64) *float64 {
	if h.total == 0 {
		return nil
	}
	rank := (h.total*percent + 99) / 100
	var cumulative uint64
	for i, count := range h.counts {
		cumulative += count
		if cumulative >= rank {
			value := h.max
			if i < len(latencyBounds) {
				value = min(value, latencyBounds[i])
			}
			return &value
		}
	}
	return nil
}

type trafficPoint struct {
	At        int64  `json:"at"`
	Total     uint64 `json:"total"`
	Cache     uint64 `json:"cache"`
	Local     uint64 `json:"local"`
	Blocked   uint64 `json:"blocked"`
	Forwarded uint64 `json:"forwarded"`
	Coalesced uint64 `json:"coalesced"`
	Other     uint64 `json:"other"`
	Errors    uint64 `json:"errors"`
}

type trafficBucket struct {
	shared      bool
	point       trafficPoint
	latency     latencyHistogram
	cacheMisses uint64
	outcomes    map[string]uint64
}

type rankCount struct {
	total   uint64
	blocked uint64
	errors  uint64
}

type forwarderKey struct {
	Address string `json:"address"`
	Network string `json:"network"`
}

type forwarderCount struct {
	attempts  uint64
	errors    uint64
	nxdomains uint64
	timeouts  uint64
	latency   latencyHistogram
}

type trafficDetails struct {
	shared     bool
	at         int64
	clients    map[string]rankCount
	subnets    map[string]rankCount
	domains    map[string]rankCount
	forwarders map[forwarderKey]forwarderCount
	limited    bool
}

type recentQuery struct {
	ID         uint64             `json:"id"`
	Time       time.Time          `json:"time"`
	Client     string             `json:"client"`
	Subnet     string             `json:"subnet"`
	Domain     string             `json:"domain"`
	Type       string             `json:"type"`
	Source     engine.QuerySource `json:"source"`
	Outcome    string             `json:"outcome"`
	ReplyCode  string             `json:"reply_code"`
	DurationMS float64            `json:"duration_ms"`
}

type trafficMonitor struct {
	snapshotMu             sync.Mutex
	scratch                [3]map[string]rankCount
	published              time.Time
	cached                 trafficSnapshot
	mu                     sync.Mutex
	started                time.Time
	retention              time.Duration
	buckets                [2 * trafficDay]trafficBucket
	details                [trafficDay]trafficDetails
	recent                 [recentLimit]recentQuery
	nextID                 uint64
	lastClient, lastSubnet string
}

func trafficSlot(at time.Time) int64 {
	return at.Unix() / int64(trafficInterval/time.Second)
}

func trafficTime(slot int64) int64 {
	return slot * int64(trafficInterval/time.Second)
}

func querySubnet(client string) string {
	addr, err := netip.ParseAddr(client)
	if err != nil {
		return ""
	}
	addr = addr.Unmap().WithZone("")
	bits := 64
	if addr.Is4() {
		bits = 24
	}
	return netip.PrefixFrom(addr, bits).Masked().String()
}

func queryFailed(outcome string) bool {
	return outcome != "NOERROR" && outcome != "NXDOMAIN" && outcome != "STALE"
}

func incrementRank(items map[string]rankCount, name string, blocked, failed bool) bool {
	if name == "" {
		return true
	}
	item, exists := items[name]
	if !exists && len(items) >= rankLimit {
		return false
	}
	item.total++
	if blocked {
		item.blocked++
	}
	if failed {
		item.errors++
	}
	items[name] = item
	return true
}

func (m *trafficMonitor) record(query engine.QueryObservation) {
	slot := trafficSlot(query.Time)
	at := trafficTime(slot)
	domain := strings.ToLower(query.Domain)
	if domain != "." {
		domain = strings.TrimSuffix(domain, ".")
	}
	failed := queryFailed(query.Outcome)
	blocked := query.Source == engine.SourceBlocked

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastClient != query.Client {
		m.lastClient = query.Client
		m.lastSubnet = querySubnet(query.Client)
	}
	subnet := m.lastSubnet
	bucket := &m.buckets[slot%int64(len(m.buckets))]
	if bucket.point.At > at {
		return
	}
	if bucket.point.At != at || bucket.outcomes == nil {
		*bucket = trafficBucket{point: trafficPoint{At: at}, outcomes: make(map[string]uint64)}
	}
	if bucket.shared {
		bucket.outcomes = maps.Clone(bucket.outcomes)
		bucket.shared = false
	}
	bucket.point.Total++
	switch query.Source {
	case engine.SourceCache:
		bucket.point.Cache++
	case engine.SourceLocal:
		bucket.point.Local++
	case engine.SourceBlocked:
		bucket.point.Blocked++
	case engine.SourceCoalesced:
		bucket.point.Coalesced++
	case engine.SourceForwarded:
		bucket.point.Forwarded++
	default:
		bucket.point.Other++
	}
	if failed {
		bucket.point.Errors++
	}
	if query.CacheMiss {
		bucket.cacheMisses++
	}
	bucket.outcomes[query.Outcome]++
	bucket.latency.add(query.Duration)

	detail := &m.details[slot%trafficDay]
	if detail.at <= at {
		if detail.at != at || detail.clients == nil {
			*detail = trafficDetails{
				at: at, clients: make(map[string]rankCount), subnets: make(map[string]rankCount),
				domains: make(map[string]rankCount), forwarders: make(map[forwarderKey]forwarderCount),
			}
		}
		if detail.shared {
			detail.clients = maps.Clone(detail.clients)
			detail.domains = maps.Clone(detail.domains)
			detail.subnets = maps.Clone(detail.subnets)
			detail.forwarders = maps.Clone(detail.forwarders)
			detail.shared = false
		}
		clientsOK := incrementRank(detail.clients, query.Client, blocked, failed)
		subnetsOK := incrementRank(detail.subnets, subnet, blocked, failed)
		domainsOK := incrementRank(detail.domains, domain, blocked, failed)
		detail.limited = detail.limited || !clientsOK || !subnetsOK || !domainsOK
		for _, attempt := range query.Attempts {
			detail.recordAttempt(attempt)
		}
	}

	if m.retention > 0 {
		m.nextID++
		m.recent[(m.nextID-1)%recentLimit] = recentQuery{
			ID: m.nextID, Time: query.Time, Client: query.Client, Subnet: subnet, Domain: domain,
			Type: query.Type, Source: query.Source, Outcome: query.Outcome, ReplyCode: query.ReplyCode,
			DurationMS: float64(query.Duration) / float64(time.Millisecond),
		}
	}
}

func (d *trafficDetails) recordAttempt(attempt engine.ForwarderAttempt) {
	key := forwarderKey{Address: attempt.Address, Network: attempt.Network}
	item, exists := d.forwarders[key]
	if !exists && len(d.forwarders) >= rankLimit {
		d.limited = true
		return
	}
	item.attempts++
	if queryFailed(attempt.Outcome) {
		item.errors++
	}
	if attempt.Outcome == "NXDOMAIN" {
		item.nxdomains++
	}
	if attempt.Outcome == "TIMEOUT" {
		item.timeouts++
	}
	item.latency.add(attempt.Duration)
	d.forwarders[key] = item
}

type namedCount struct {
	Name  string `json:"name"`
	Count uint64 `json:"count"`
}

type forwarderStats struct {
	forwarderKey
	Attempts  uint64   `json:"attempts"`
	Errors    uint64   `json:"errors"`
	NXDomains uint64   `json:"nxdomains"`
	Timeouts  uint64   `json:"timeouts"`
	P50       *float64 `json:"p50_ms"`
	P95       *float64 `json:"p95_ms"`
}

type trafficSnapshot struct {
	StartedAt        time.Time               `json:"started_at"`
	IntervalSec      int                     `json:"interval_sec"`
	RetentionSec     int                     `json:"retention_sec"`
	Series           []trafficPoint          `json:"series"`
	Previous         []trafficPoint          `json:"previous"`
	Total            uint64                  `json:"total"`
	PreviousTotal    uint64                  `json:"previous_total"`
	Peak             uint64                  `json:"peak"`
	QueriesPerSecond float64                 `json:"queries_per_second"`
	Blocked          uint64                  `json:"blocked"`
	Errors           uint64                  `json:"errors"`
	CacheHits        uint64                  `json:"cache_hits"`
	CacheMisses      uint64                  `json:"cache_misses"`
	ActiveClients    int                     `json:"active_clients"`
	P50              *float64                `json:"p50_ms"`
	P95              *float64                `json:"p95_ms"`
	Outcomes         []namedCount            `json:"outcomes"`
	Rankings         map[string][]namedCount `json:"rankings"`
	RankingsLimited  bool                    `json:"rankings_limited"`
	Forwarders       []forwarderStats        `json:"forwarders"`
}

func mergeRanks(into, from map[string]rankCount) {
	for key, item := range from {
		total := into[key]
		total.total += item.total
		total.blocked += item.blocked
		total.errors += item.errors
		into[key] = total
	}
}

func compareCounts(a, b namedCount) int {
	if order := cmp.Compare(b.Count, a.Count); order != 0 {
		return order
	}
	return cmp.Compare(a.Name, b.Name)
}

func topCounts(items map[string]rankCount, value func(rankCount) uint64) []namedCount {
	const limit = 10
	result := make([]namedCount, 0, limit)
	for name, item := range items {
		candidate := namedCount{Name: name, Count: value(item)}
		if candidate.Count == 0 || len(result) == limit && compareCounts(candidate, result[limit-1]) >= 0 {
			continue
		}
		i, _ := slices.BinarySearchFunc(result, candidate, compareCounts)
		if len(result) < limit {
			result = append(result, namedCount{})
		}
		copy(result[i+1:], result[i:])
		result[i] = candidate
	}
	return result
}

func (m *trafficMonitor) snapshot(now time.Time) trafficSnapshot {
	m.snapshotMu.Lock()
	defer m.snapshotMu.Unlock()
	return m.aggregate(now)
}

func (m *trafficMonitor) aggregate(now time.Time) trafficSnapshot {
	current := trafficSlot(now)
	resp := trafficSnapshot{
		IntervalSec: int(trafficInterval / time.Second),
		Series:      make([]trafficPoint, 0, trafficDay),
		Previous:    make([]trafficPoint, 0, trafficDay),
		Forwarders:  make([]forwarderStats, 0),
		Outcomes:    make([]namedCount, 0),
	}
	for i, table := range m.scratch {
		if table == nil {
			m.scratch[i] = make(map[string]rankCount)
		}
	}
	clients, subnets, domains := m.scratch[0], m.scratch[1], m.scratch[2]
	forwarders := make(map[forwarderKey]forwarderCount)
	outcomes := make(map[string]uint64)
	var latency latencyHistogram

	m.mu.Lock()
	resp.StartedAt = m.started
	resp.RetentionSec = int(m.retention / time.Second)
	for i := range m.buckets {
		m.buckets[i].shared = true
	}
	for i := range m.details {
		m.details[i].shared = true
	}
	buckets, details := m.buckets, m.details
	m.mu.Unlock()

	for slot := current - 2*trafficDay + 1; slot <= current; slot++ {
		at := trafficTime(slot)
		bucket := &buckets[slot%int64(len(buckets))]
		point := trafficPoint{At: at}
		if bucket.point.At == at {
			point = bucket.point
		}
		if slot <= current-trafficDay {
			resp.Previous = append(resp.Previous, point)
			resp.PreviousTotal += point.Total
			continue
		}
		resp.Series = append(resp.Series, point)
		resp.Total += point.Total
		resp.Peak = max(resp.Peak, point.Total)
		resp.Blocked += point.Blocked
		resp.Errors += point.Errors
		resp.CacheHits += point.Cache
		if bucket.point.At == at {
			resp.CacheMisses += bucket.cacheMisses
			latency.merge(bucket.latency)
			for label, count := range bucket.outcomes {
				outcomes[label] += count
			}
		}

		detail := &details[slot%trafficDay]
		if detail.at == at {
			mergeRanks(clients, detail.clients)
			mergeRanks(subnets, detail.subnets)
			mergeRanks(domains, detail.domains)
			resp.RankingsLimited = resp.RankingsLimited || detail.limited
			for key, item := range detail.forwarders {
				sum := forwarders[key]
				sum.attempts += item.attempts
				sum.errors += item.errors
				sum.nxdomains += item.nxdomains
				sum.timeouts += item.timeouts
				sum.latency.merge(item.latency)
				forwarders[key] = sum
			}
		}
	}

	if elapsed := now.Sub(time.Unix(resp.Series[0].At, 0)); elapsed > 0 {
		if resp.StartedAt.After(time.Unix(resp.Series[0].At, 0)) {
			elapsed = now.Sub(resp.StartedAt)
		}
		if elapsed > 0 {
			resp.QueriesPerSecond = float64(resp.Total) / elapsed.Seconds()
		}
	}
	resp.ActiveClients = len(clients)
	resp.P50 = latency.percentile(50)
	resp.P95 = latency.percentile(95)
	for name, count := range outcomes {
		resp.Outcomes = append(resp.Outcomes, namedCount{Name: name, Count: count})
	}
	slices.SortFunc(resp.Outcomes, compareCounts)
	total := func(item rankCount) uint64 { return item.total }
	blocked := func(item rankCount) uint64 { return item.blocked }
	resp.Rankings = map[string][]namedCount{
		"clients":         topCounts(clients, total),
		"subnets":         topCounts(subnets, total),
		"domains":         topCounts(domains, total),
		"blocked_clients": topCounts(clients, blocked),
		"blocked_domains": topCounts(domains, blocked),
		"failed_domains":  topCounts(domains, func(item rankCount) uint64 { return item.errors }),
	}
	clear(clients)
	clear(subnets)
	clear(domains)
	for key, item := range forwarders {
		resp.Forwarders = append(resp.Forwarders, forwarderStats{
			forwarderKey: key, Attempts: item.attempts, Errors: item.errors, NXDomains: item.nxdomains,
			Timeouts: item.timeouts, P50: item.latency.percentile(50), P95: item.latency.percentile(95),
		})
	}
	slices.SortFunc(resp.Forwarders, func(a, b forwarderStats) int {
		if order := cmp.Compare(b.Attempts, a.Attempts); order != 0 {
			return order
		}
		if order := cmp.Compare(a.Address, b.Address); order != 0 {
			return order
		}
		return cmp.Compare(a.Network, b.Network)
	})
	return resp
}

func (m *trafficMonitor) publishedSnapshot(now time.Time) trafficSnapshot {
	m.snapshotMu.Lock()
	defer m.snapshotMu.Unlock()
	if m.published.IsZero() || trafficSlot(now) != trafficSlot(m.published) || now.Sub(m.published) >= time.Second {
		m.cached = m.aggregate(now)
		m.published = now
	}
	return m.cached
}

func (s *Server) handleTraffic(c *fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	return c.JSON(s.traffic.publishedSnapshot(time.Now()))
}

type queryFilter struct {
	domain, client, kind, source, outcome string
	at                                    int64
}

func (f queryFilter) matches(item recentQuery) bool {
	if f.at != 0 && trafficTime(trafficSlot(item.Time)) != f.at {
		return false
	}
	if f.client != "" && item.Client != f.client && item.Subnet != f.client {
		return false
	}
	if f.kind != "" && item.Type != f.kind {
		return false
	}
	if f.source != "" && string(item.Source) != f.source {
		return false
	}
	if f.outcome == "errors" {
		if !queryFailed(item.Outcome) {
			return false
		}
	} else if f.outcome != "" && item.Outcome != f.outcome {
		return false
	}
	return strings.Contains(item.Domain, f.domain)
}

func (m *trafficMonitor) recentQueries(now time.Time, filter queryFilter) []recentQuery {
	result := make([]recentQuery, 0, 100)
	m.mu.Lock()
	if m.retention <= 0 {
		m.mu.Unlock()
		return result
	}
	cutoff := now.Add(-m.retention)
	for offset := uint64(0); offset < min(m.nextID, recentLimit); offset++ {
		i := (m.nextID - 1 - offset) % recentLimit
		item := m.recent[i]
		if item.Time.Before(cutoff) {
			m.recent[i] = recentQuery{}
		} else if len(result) < 100 && filter.matches(item) {
			result = append(result, item)
		}
	}
	m.mu.Unlock()
	slices.SortFunc(result, func(a, b recentQuery) int {
		return b.Time.Compare(a.Time)
	})
	return result
}

func (s *Server) handleRecentQueries(c *fiber.Ctx) error {
	at, _ := strconv.ParseInt(c.Query("at"), 10, 64)
	filter := queryFilter{
		domain: strings.ToLower(strings.TrimSpace(c.Query("domain"))),
		client: strings.TrimSpace(c.Query("client")),
		kind:   strings.ToUpper(strings.TrimSpace(c.Query("type"))),
		source: c.Query("source"), outcome: c.Query("outcome"), at: at,
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(s.traffic.recentQueries(time.Now(), filter))
}
