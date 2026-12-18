package cache

import (
	"github.com/wiredlush/luna-dns/pkg/dns"
	"github.com/wiredlush/luna-dns/pkg/entry"
)

type Key struct {
	Revision                                              uint64
	Name                                                  string
	Type, Class                                           uint16
	CheckingDisabled, AuthenticatedData, RecursionDesired bool
	DNSSEC                                                bool
	UDPSize                                               uint16
}

func KeyFor(m *dns.Msg) (Key, bool) {
	if m.Opcode != dns.OpcodeQuery || len(m.Question) != 1 || len(m.Answer)+len(m.Ns) > 0 {
		return Key{}, false
	}
	q := m.Question[0]
	if q.Qtype == dns.TypeAXFR || q.Qtype == dns.TypeIXFR {
		return Key{}, false
	}
	k := Key{Name: entry.Normalize(q.Name), Type: q.Qtype, Class: q.Qclass, CheckingDisabled: m.CheckingDisabled, AuthenticatedData: m.AuthenticatedData, RecursionDesired: m.RecursionDesired}
	if len(m.Extra) > 0 {
		opt, ok := m.Extra[0].(*dns.OPT)
		if !ok || len(m.Extra) != 1 || len(opt.Option) > 0 || opt.Version() != 0 || opt.Z() != 0 {
			return Key{}, false
		}
		k.DNSSEC = opt.Do()
		k.UDPSize = opt.UDPSize()
		if k.UDPSize == 0 {
			return Key{}, false
		}
	}
	return k, true
}
