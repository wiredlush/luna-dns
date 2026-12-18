package engine

import (
	"encoding/binary"
	"hash/maphash"
	"net/netip"
	"sync/atomic"

	"github.com/wiredlush/luna-dns/pkg/cache"
	"github.com/wiredlush/luna-dns/pkg/dns"
)

type wireRule struct {
	revision uint64
	question string
	domain   string
	source   QuerySource
	answer   [28]byte
	size     int
}

type wireNameTable [256]atomic.Pointer[string]

var wireNameSeed = maphash.MakeSeed()

func (t *wireNameTable) intern(name []byte) string {
	slot := &t[byte(maphash.Bytes(wireNameSeed, name))]
	if p := slot.Load(); p != nil && *p == string(name) {
		return *p
	}
	owned := string(name)
	slot.Store(&owned)
	return owned
}

const (
	wireRD    = 0x0100
	wireCD    = 0x0010
	wireReply = 0x8080
)

func (e *Engine) fastUDP(buf []byte) (n int, domain string, qtype uint16, source QuerySource) {
	if len(buf) < 21 || len(buf) > 12+255+4 || cap(buf)-len(buf) < 28 {
		return
	}
	flags := binary.BigEndian.Uint16(buf[2:])
	if flags & ^uint16(wireRD|wireCD) != 0 || binary.BigEndian.Uint64(buf[4:]) != 1<<48 {
		return
	}
	end := len(buf) - 5
	if buf[end] != 0 || binary.BigEndian.Uint16(buf[end+3:]) != dns.ClassINET {
		return
	}
	typ := binary.BigEndian.Uint16(buf[end+1:])
	if typ != dns.TypeA && typ != dns.TypeAAAA {
		return
	}
	question := buf[12:]
	version := e.ruleRevision.Load()
	slot := &e.wireRules[byte(maphash.Bytes(wireNameSeed, question))]
	if rule := slot.Load(); rule != nil && rule.revision == version && rule.question == string(question) {
		binary.BigEndian.PutUint16(buf[2:], flags|wireReply)
		binary.BigEndian.PutUint16(buf[6:], 1)
		copy(buf[len(buf):len(buf)+rule.size], rule.answer[:])
		return len(buf) + rule.size, rule.domain, typ, rule.source
	}
	var scratch [254]byte
	name := scratch[:0]
	for i := 12; i < end; {
		size := int(buf[i])
		i++
		if size == 0 || size > 63 || i+size > end {
			return
		}
		if len(name) > 0 {
			name = append(name, '.')
		}
		for _, c := range buf[i : i+size] {
			switch {
			case c >= 'A' && c <= 'Z':
				c += 'a' - 'A'
			case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
			default:
				return
			}
			name = append(name, c)
		}
		i += size
	}
	if len(name) == int(buf[12]) {
		return
	}

	var ip [4]byte
	ttl := uint32(3600)
	if typ == dns.TypeA {
		e.hostMu.RLock()
		host := e.hostTree.LookupName(string(name))
		e.hostMu.RUnlock()
		if host != "" {
			addr, err := netip.ParseAddr(host)
			if err != nil || !addr.Is4() {
				return
			}
			ip = addr.As4()
			source = SourceLocal
		}
	}
	if source == "" {
		e.blocklistMu.RLock()
		blocked := e.blocklistTree.LookupName(string(name)) != ""
		e.blocklistMu.RUnlock()
		if blocked {
			source = SourceBlocked
		}
	}
	if source == "" {
		if typ != dns.TypeA {
			return
		}
		key := cache.Key{Revision: e.revision.Load(), Name: string(name), Type: typ, Class: dns.ClassINET, RecursionDesired: flags&wireRD != 0, CheckingDisabled: flags&wireCD != 0}
		var ok bool
		ip, ttl, flags, ok = e.cache.LookupIPv4(key)
		if !ok {
			return
		}
		source = SourceCache
	} else {
		flags |= wireReply
	}

	binary.BigEndian.PutUint16(buf[2:], flags)
	binary.BigEndian.PutUint16(buf[6:], 1)
	rr := buf[len(buf) : len(buf)+28]
	binary.BigEndian.PutUint16(rr, 0xc00c)
	binary.BigEndian.PutUint16(rr[2:], typ)
	binary.BigEndian.PutUint16(rr[4:], dns.ClassINET)
	binary.BigEndian.PutUint32(rr[6:], ttl)
	size := 4
	if typ == dns.TypeAAAA {
		size = 16
		clear(rr[12:28])
	} else {
		copy(rr[12:16], ip[:])
	}
	binary.BigEndian.PutUint16(rr[10:], uint16(size))
	domain = e.wireNames.intern(name)
	if source == SourceLocal || source == SourceBlocked {
		rule := &wireRule{revision: version, question: string(question), domain: domain, source: source, size: 12 + size}
		copy(rule.answer[:], rr[:rule.size])
		slot.Store(rule)
	}
	return len(buf) + 12 + size, domain, typ, source
}
