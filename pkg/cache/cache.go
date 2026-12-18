package cache

import (
	"container/list"
	"hash/maphash"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wiredlush/luna-dns/pkg/dns"
	"github.com/wiredlush/luna-dns/pkg/entry"
)

const DefaultCapacity = 16384

type Cache struct {
	shards   []shard
	seed     maphash.Seed
	ttl      time.Duration
	staleTTL time.Duration
	now      func() time.Time
}

type shard struct {
	sync.RWMutex
	entries  map[Key]*list.Element
	order    list.List
	capacity int
}

type cacheEntry struct {
	key              Key
	created, expires time.Time
	msg              *dns.Msg
	hits             atomic.Uint32
	refreshing       atomic.Bool
	negative         bool
	stale            bool
	ipv4             [4]byte
	wireFlags        uint16
}

func NewCache(ttl time.Duration) *Cache { return WithCapacity(ttl, DefaultCapacity) }

func WithCapacity(ttl time.Duration, capacity int) *Cache {
	if capacity <= 0 {
		capacity = DefaultCapacity
	}
	n := 1
	if capacity >= 1024 {
		n = 16
	}
	return newCache(ttl, capacity, n)
}

func newCache(ttl time.Duration, capacity, n int) *Cache {
	c := &Cache{ttl: ttl, seed: maphash.MakeSeed(), now: time.Now, shards: make([]shard, n)}
	for i := range c.shards {
		s := &c.shards[i]
		s.entries = make(map[Key]*list.Element)
		s.capacity = capacity / n
		if i < capacity%n {
			s.capacity++
		}
	}
	return c
}

func (c *Cache) shard(k Key) *shard {
	if len(c.shards) == 1 {
		return &c.shards[0]
	}
	return &c.shards[maphash.String(c.seed, k.Name)%uint64(len(c.shards))]
}

func (c *Cache) Len() int {
	total := 0
	for i := range c.shards {
		s := &c.shards[i]
		s.RLock()
		total += len(s.entries)
		s.RUnlock()
	}
	return total
}

func (c *Cache) SetStaleTTL(grace time.Duration) {
	c.staleTTL = max(0, grace)
}

func staleEligible(k Key, m *dns.Msg) bool {
	if k.DNSSEC || m.AuthenticatedData || m.IsTsig() != nil {
		return false
	}
	for _, section := range [][]dns.RR{m.Answer, m.Ns, m.Extra} {
		for _, rr := range section {
			switch rr.Header().Rrtype {
			case dns.TypeDS, dns.TypeDNSKEY, dns.TypeRRSIG, dns.TypeNSEC, dns.TypeNSEC3, dns.TypeNSEC3PARAM, dns.TypeCDS, dns.TypeCDNSKEY, dns.TypeSIG, dns.TypeTSIG, dns.TypeKEY, dns.TypeDLV, dns.TypeTA:
				return false
			case dns.TypeOPT:
				if rr.(*dns.OPT).Do() {
					return false
				}
			}
		}
	}
	return true
}

func (item *cacheEntry) retained(now time.Time, grace time.Duration) bool {
	return item.stale && now.Sub(item.expires) < grace
}

func (c *Cache) LookupStale(k Key) *dns.Msg {
	if c.staleTTL <= 0 {
		return nil
	}
	item := c.find(k)
	if item == nil {
		return nil
	}
	now := c.now()
	if now.Before(item.expires) || !item.retained(now, c.staleTTL) {
		return nil
	}
	result := copyReply(item.msg, 0, nil)
	result.AuthenticatedData = false
	for _, section := range [][]dns.RR{result.Answer, result.Ns, result.Extra} {
		for _, rr := range section {
			if rr.Header().Rrtype != dns.TypeOPT {
				rr.Header().Ttl = 0
			}
		}
	}
	return result
}

func (c *Cache) Lookup(k Key) *dns.Msg {
	msg, _ := c.lookup(k, false, nil)
	return msg
}

func (c *Cache) LookupFresh(k Key) (*dns.Msg, bool) {
	return c.lookup(k, true, nil)
}

const popularHits = 4

func (c *Cache) LookupInto(k Key, dst *dns.Msg) (hit, refresh bool) {
	msg, refresh := c.lookup(k, true, dst)
	return msg != nil, refresh
}

func (c *Cache) lookup(k Key, prefetch bool, dst *dns.Msg) (*dns.Msg, bool) {
	item := c.find(k)
	if item == nil {
		return nil, false
	}
	now := c.now()
	remaining := item.expires.Sub(now)
	if remaining <= 0 {
		return nil, false
	}
	hits := item.hits.Load()
	if hits < popularHits {
		hits = item.hits.Add(1)
	}
	lifetime := item.expires.Sub(item.created)
	refresh := prefetch && !item.negative && hits >= popularHits &&
		lifetime >= 10*time.Second && remaining <= lifetime/10 &&
		item.refreshing.CompareAndSwap(false, true)
	age := uint32(max(0, now.Sub(item.created)/time.Second))
	return copyReply(item.msg, age, dst), refresh
}

func copyReply(msg *dns.Msg, age uint32, dst *dns.Msg) *dns.Msg {
	if dst != nil {
		id, rd, cd := dst.Id, dst.RecursionDesired, dst.CheckingDisabled
		dst.MsgHdr = msg.MsgHdr
		dst.Id, dst.RecursionDesired, dst.CheckingDisabled = id, rd, cd
		dst.Compress = msg.Compress
		dst.Answer, dst.Ns, dst.Extra = nil, nil, nil
	}
	if len(msg.Answer) == 1 && len(msg.Question) == 1 && len(msg.Ns) == 0 && len(msg.Extra) == 0 {
		switch rr := msg.Answer[0].(type) {
		case *dns.A:
			if len(rr.A) <= 16 {
				r, out := newAddressReply(msg, dst, *rr)
				r.record.Hdr.Ttl -= age
				r.record.A = r.cloneIP(rr.A)
				r.answer[0] = &r.record
				return out
			}
		case *dns.AAAA:
			if len(rr.AAAA) <= 16 {
				r, out := newAddressReply(msg, dst, *rr)
				r.record.Hdr.Ttl -= age
				r.record.AAAA = r.cloneIP(rr.AAAA)
				r.answer[0] = &r.record
				return out
			}
		}
	}
	result := msg.Copy()
	if dst != nil {
		header, question := dst.MsgHdr, dst.Question
		*dst = *result
		dst.MsgHdr, dst.Question = header, question
		result = dst
	}
	if age == 0 {
		return result
	}
	for _, section := range [][]dns.RR{result.Answer, result.Ns, result.Extra} {
		for _, rr := range section {
			if rr.Header().Rrtype != dns.TypeOPT {
				rr.Header().Ttl -= age
			}
		}
	}
	return result
}

type addressReply[T any] struct {
	answer [1]dns.RR
	record T
	ip     [16]byte
}

func newAddressReply[T any](msg, dst *dns.Msg, rr T) (*addressReply[T], *dns.Msg) {
	var r *addressReply[T]
	if dst == nil {
		full := new(struct {
			msg      dns.Msg
			question [1]dns.Question
			data     addressReply[T]
		})
		full.question[0] = msg.Question[0]
		dst = &full.msg
		dst.MsgHdr = msg.MsgHdr
		dst.Compress = msg.Compress
		dst.Question = full.question[:]
		r = &full.data
	} else {
		r = new(addressReply[T])
	}
	r.record = rr
	dst.Answer = r.answer[:]
	return r, dst
}

func (r *addressReply[T]) cloneIP(ip []byte) []byte {
	if ip == nil {
		return nil
	}
	n := copy(r.ip[:], ip)
	return r.ip[:n:n]
}

func negativeTTL(k Key, msg *dns.Msg) uint32 {
	if len(msg.Question) != 1 || len(msg.Answer) != 0 || !msg.Response {
		return 0
	}
	q := msg.Question[0]
	if q.Qtype != k.Type || q.Qclass != k.Class || entry.Normalize(q.Name) != k.Name {
		return 0
	}
	var ttl uint32
	found := false
	for _, rr := range msg.Ns {
		if soa, ok := rr.(*dns.SOA); ok {
			if found || soa.Hdr.Rrtype != dns.TypeSOA || soa.Hdr.Class != k.Class || !dns.IsSubDomain(soa.Hdr.Name, q.Name) {
				return 0
			}
			found = true
			ttl = min(soa.Hdr.Ttl, soa.Minttl)
		}
	}
	return ttl
}

func (c *Cache) Store(k Key, msg *dns.Msg) {
	if msg == nil || msg.Truncated || (msg.Rcode != dns.RcodeSuccess && msg.Rcode != dns.RcodeNameError) || msg.IsTsig() != nil {
		return
	}
	item := c.prepare(k, msg)
	s := c.shard(k)
	s.Lock()
	defer s.Unlock()
	if old := s.entries[k]; old != nil {
		s.remove(old)
	}
	if item == nil {
		return
	}
	s.entries[k] = s.order.PushBack(item)
	if len(s.entries) > s.capacity {
		for range min(4, s.capacity-1) {
			front := s.order.Front()
			victim := front.Value.(*cacheEntry)
			if victim.hits.Load() < popularHits || !item.created.Before(victim.expires) {
				break
			}
			victim.hits.Store(0)
			s.order.MoveToBack(front)
		}
		s.remove(s.order.Front())
	}
}

func (s *shard) remove(elem *list.Element) {
	delete(s.entries, elem.Value.(*cacheEntry).key)
	s.order.Remove(elem)
}

func (c *Cache) Search(question []dns.Question) []dns.RR {
	if k, ok := KeyFor(&dns.Msg{Question: question}); ok {
		if msg := c.Lookup(k); msg != nil {
			return msg.Answer
		}
	}
	return nil
}

func (c *Cache) Insert(question []dns.Question, answer []dns.RR) {
	if k, ok := KeyFor(&dns.Msg{Question: question}); ok {
		c.Store(k, &dns.Msg{Question: question, Answer: answer})
	}
}

func (c *Cache) prepare(k Key, msg *dns.Msg) *cacheEntry {
	ttl := uint32(c.ttl / time.Second)
	negative := msg.Rcode == dns.RcodeNameError || len(msg.Answer) == 0
	if negative {
		ttl = min(ttl, negativeTTL(k, msg))
		if ttl == 0 {
			return nil
		}
	}
	copyMsg := copyReply(msg, 0, nil)
	for _, section := range [][]dns.RR{copyMsg.Answer, copyMsg.Ns, copyMsg.Extra} {
		for _, rr := range section {
			if opt, ok := rr.(*dns.OPT); ok {
				if len(opt.Option) > 0 {
					return nil
				}
				continue
			}
			h := rr.Header()
			if h.Ttl >= 1<<31 {
				return nil
			}
			h.Ttl = min(h.Ttl, uint32(c.ttl/time.Second))
			if negative && h.Rrtype == dns.TypeSOA {
				h.Ttl = min(h.Ttl, ttl)
			}
			ttl = min(ttl, h.Ttl)
		}
	}
	if ttl == 0 {
		return nil
	}
	now := c.now()
	item := &cacheEntry{key: k, created: now, expires: now.Add(time.Duration(ttl) * time.Second), msg: copyMsg, negative: negative, stale: c.staleTTL > 0 && !negative && staleEligible(k, copyMsg)}

	item.prepareIPv4()
	return item
}

func (c *Cache) find(k Key) *cacheEntry {
	s := c.shard(k)
	s.RLock()
	elem := s.entries[k]
	s.RUnlock()
	if elem == nil {
		return nil
	}
	return elem.Value.(*cacheEntry)
}
