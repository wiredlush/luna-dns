package cache

import (
	"time"

	"github.com/wiredlush/luna-dns/pkg/dns"
	"github.com/wiredlush/luna-dns/pkg/entry"
)

func (item *cacheEntry) prepareIPv4() {
	k, m := item.key, item.msg
	if k.Type != dns.TypeA || k.Class != dns.ClassINET || k.DNSSEC || k.AuthenticatedData || k.UDPSize != 0 ||
		!m.Response || m.Opcode != dns.OpcodeQuery || m.Rcode != dns.RcodeSuccess || m.Zero || m.AuthenticatedData || m.Truncated ||
		len(m.Question) != 1 || len(m.Answer) != 1 || len(m.Ns) != 0 || len(m.Extra) != 0 {
		return
	}
	q := m.Question[0]
	rr, ok := m.Answer[0].(*dns.A)
	if !ok || q.Qtype != k.Type || q.Qclass != k.Class || rr.Hdr.Rrtype != k.Type || rr.Hdr.Class != k.Class ||
		entry.Normalize(q.Name) != k.Name || entry.Normalize(rr.Hdr.Name) != k.Name {
		return
	}
	ip := rr.A.To4()
	if ip == nil {
		return
	}
	item.ipv4 = [4]byte(ip)
	item.wireFlags = 0x8000
	if m.Authoritative {
		item.wireFlags |= 0x0400
	}
	if k.RecursionDesired {
		item.wireFlags |= 0x0100
	}
	if m.RecursionAvailable {
		item.wireFlags |= 0x0080
	}
	if k.CheckingDisabled {
		item.wireFlags |= 0x0010
	}
}

func (c *Cache) LookupIPv4(k Key) (ip [4]byte, ttl uint32, flags uint16, ok bool) {
	item := c.find(k)
	if item == nil || item.wireFlags == 0 {
		return
	}
	remaining := item.expires.Sub(c.now())
	if remaining <= 0 {
		return
	}
	hits := item.hits.Load()
	if hits >= popularHits-1 {
		lifetime := item.expires.Sub(item.created)
		if lifetime >= 10*time.Second && remaining <= lifetime/10 && !item.refreshing.Load() {
			return
		}
	}
	if hits < popularHits {
		item.hits.Add(1)
	}
	ttl = uint32((remaining + time.Second - 1) / time.Second)
	return item.ipv4, ttl, item.wireFlags, true
}
