package engine

import (
	"net"
	"net/netip"

	"github.com/wiredlush/luna-dns/pkg/dns"
	"github.com/wiredlush/luna-dns/pkg/entry"
)

type responseBuffer struct {
	dns.Msg
	answer [1]dns.RR
	a      dns.A
	aaaa   dns.AAAA
	ip     [4]byte
}

func (b *responseBuffer) ipv4(name string, ip [4]byte) {
	b.ip = ip
	b.a = dns.A{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 3600}, A: b.ip[:]}
	b.answer[0] = &b.a
	b.Answer = b.answer[:]
}

func (e *Engine) query(request *dns.Msg, reply *responseBuffer, obs *QueryObservation) {
	q := request.Question[0]
	name, valid := entry.CanonicalHost(q.Name)
	if valid && q.Qclass == dns.ClassINET {
		if q.Qtype == dns.TypeA {
			e.hostMu.RLock()
			ip := e.hostTree.LookupName(name)
			e.hostMu.RUnlock()
			if ip != "" {
				if addr, err := netip.ParseAddr(ip); err == nil && addr.Is4() {
					e.stats.CustomQueries.Add(1)
					if obs != nil {
						obs.Source = SourceLocal
					}
					reply.ipv4(q.Name, addr.As4())
					return
				}
			}
		}
		e.blocklistMu.RLock()
		blocked := e.blocklistTree.LookupName(name) != ""
		e.blocklistMu.RUnlock()
		if blocked {
			e.stats.BlockedQueries.Add(1)
			if obs != nil {
				obs.Source = SourceBlocked
			}
			switch q.Qtype {
			case dns.TypeA:
				reply.ipv4(q.Name, [4]byte{})
			case dns.TypeAAAA:
				reply.aaaa = dns.AAAA{Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeAAAA, Class: dns.ClassINET, Ttl: 3600}, AAAA: net.IPv6zero}
				reply.answer[0] = &reply.aaaa
				reply.Answer = reply.answer[:]
			}
			return
		}
	}
	e.forward(request, &reply.Msg, obs)
}
