package dns

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
)

const (
	MinMsgSize          = 512
	MaxMsgSize          = 65535
	OpcodeQuery         = 0
	OpcodeNotify        = 4
	OpcodeUpdate        = 5
	ClassINET           = 1
	ClassCHAOS          = 3
	ClassANY            = 255
	RcodeSuccess        = 0
	RcodeFormatError    = 1
	RcodeServerFailure  = 2
	RcodeNameError      = 3
	RcodeNotImplemented = 4
	RcodeRefused        = 5
	TypeA               = 1
	TypeNS              = 2
	TypeCNAME           = 5
	TypeSOA             = 6
	TypePTR             = 12
	TypeMX              = 15
	TypeTXT             = 16
	TypeSIG             = 24
	TypeKEY             = 25
	TypeAAAA            = 28
	TypeSRV             = 33
	TypeDNAME           = 39
	TypeOPT             = 41
	TypeDS              = 43
	TypeRRSIG           = 46
	TypeNSEC            = 47
	TypeDNSKEY          = 48
	TypeNSEC3           = 50
	TypeNSEC3PARAM      = 51
	TypeCDS             = 59
	TypeCDNSKEY         = 60
	TypeSVCB            = 64
	TypeHTTPS           = 65
	TypeTSIG            = 250
	TypeIXFR            = 251
	TypeAXFR            = 252
	TypeANY             = 255
	TypeCAA             = 257
	TypeTA              = 32768
	TypeDLV             = 32769
	EDNS0COOKIE         = 10
)

var ErrBuf = errors.New("dns: short buffer")
var RcodeToString = map[int]string{
	0: "NOERROR", 1: "FORMERR", 2: "SERVFAIL", 3: "NXDOMAIN", 4: "NOTIMP", 5: "REFUSED", 6: "YXDOMAIN", 7: "YXRRSET", 8: "NXRRSET", 9: "NOTAUTH", 10: "NOTZONE", 11: "DSOTYPENI", 16: "BADVERS", 17: "BADKEY", 18: "BADTIME", 19: "BADMODE", 20: "BADNAME", 21: "BADALG", 22: "BADTRUNC", 23: "BADCOOKIE",
}

type Type uint16

var typeNames = map[Type]string{1: "A", 2: "NS", 5: "CNAME", 6: "SOA", 12: "PTR", 15: "MX", 16: "TXT", 24: "SIG", 25: "KEY", 28: "AAAA", 33: "SRV", 35: "NAPTR", 39: "DNAME", 41: "OPT", 43: "DS", 44: "SSHFP", 46: "RRSIG", 47: "NSEC", 48: "DNSKEY", 50: "NSEC3", 51: "NSEC3PARAM", 52: "TLSA", 59: "CDS", 60: "CDNSKEY", 64: "SVCB", 65: "HTTPS", 250: "TSIG", 251: "IXFR", 252: "AXFR", 255: "ANY", 257: "CAA", 32768: "TA", 32769: "DLV"}

func (t Type) String() string {
	if name := typeNames[t]; name != "" {
		return name
	}
	return "TYPE" + strconv.Itoa(int(t))
}

type MsgHdr struct {
	Id                                                             uint16
	Response                                                       bool
	Opcode                                                         int
	Authoritative, Truncated, RecursionDesired, RecursionAvailable bool
	Zero, AuthenticatedData, CheckingDisabled                      bool
	Rcode                                                          int
}

type Question struct {
	Name          string
	Qtype, Qclass uint16
}
type Msg struct {
	MsgHdr
	Compress          bool
	Question          []Question
	Answer, Ns, Extra []RR
	wire              *wireImage
}
type RR_Header struct {
	Name          string
	Rrtype, Class uint16
	Ttl           uint32
	Rdlength      uint16
}
type RR interface{ Header() *RR_Header }

type A struct {
	Hdr RR_Header
	A   net.IP
}
type AAAA struct {
	Hdr  RR_Header
	AAAA net.IP
}
type CNAME struct {
	Hdr    RR_Header
	Target string
}
type NS struct {
	Hdr RR_Header
	Ns  string
}
type PTR struct {
	Hdr RR_Header
	Ptr string
}
type SOA struct {
	Hdr                                    RR_Header
	Ns, Mbox                               string
	Serial, Refresh, Retry, Expire, Minttl uint32
}
type MX struct {
	Hdr        RR_Header
	Preference uint16
	Mx         string
}
type TXT struct {
	Hdr RR_Header
	Txt []string
}
type SRV struct {
	Hdr                    RR_Header
	Priority, Weight, Port uint16
	Target                 string
}
type RawRR struct {
	Hdr  RR_Header
	Data []byte
}
type OPT struct {
	Hdr    RR_Header
	Option []EDNS0
}
type EDNS0 interface{ Option() uint16 }
type EDNS0_LOCAL struct {
	Code uint16
	Data []byte
}
type EDNS0_COOKIE struct {
	Code   uint16
	Cookie string
}

func (o *EDNS0_LOCAL) Option() uint16    { return o.Code }
func (o *EDNS0_COOKIE) Option() uint16   { return EDNS0COOKIE }
func (o *OPT) UDPSize() uint16           { return o.Hdr.Class }
func (o *OPT) SetUDPSize(size uint16)    { o.Hdr.Class = size }
func (o *OPT) Do() bool                  { return o.Hdr.Ttl&0x8000 != 0 }
func (o *OPT) SetDo()                    { o.Hdr.Ttl |= 0x8000 }
func (o *OPT) Z() uint16                 { return uint16(o.Hdr.Ttl & 0x7fff) }
func (o *OPT) Version() uint8            { return uint8(o.Hdr.Ttl >> 16) }
func (o *OPT) SetVersion(v uint8)        { o.Hdr.Ttl = o.Hdr.Ttl&0xff00ffff | uint32(v)<<16 }
func (o *OPT) ExtendedRcode() int        { return int(o.Hdr.Ttl>>24) << 4 }
func (o *OPT) SetExtendedRcode(v uint16) { o.Hdr.Ttl = o.Hdr.Ttl&0xffffff | uint32(v>>4)<<24 }

func Id() uint16 { var id [2]byte; rand.Read(id[:]); return binary.BigEndian.Uint16(id[:]) }
func Fqdn(name string) string {
	if strings.HasSuffix(name, ".") {
		return name
	}
	return name + "."
}
func IsSubDomain(parent, child string) bool {
	p, c := Fqdn(parent), Fqdn(child)
	if p == "." || strings.EqualFold(p, c) {
		return true
	}
	i := len(c) - len(p) - 1
	if i < 0 || c[i] != '.' || !strings.EqualFold(c[i+1:], p) {
		return false
	}
	count := 0
	for i > 0 && c[i-1] == '\\' {
		count++
		i--
	}
	return count%2 == 0
}
func (m *Msg) SetQuestion(name string, typ uint16) *Msg {
	*m = Msg{MsgHdr: MsgHdr{Id: Id(), RecursionDesired: true}, Question: []Question{{name, typ, ClassINET}}}
	return m
}
func (m *Msg) SetReply(q *Msg) *Msg {
	*m = Msg{MsgHdr: MsgHdr{Id: q.Id, Response: true, Opcode: q.Opcode, RecursionDesired: q.RecursionDesired, CheckingDisabled: q.CheckingDisabled}, Question: slices.Clone(q.Question)}
	return m
}
func (m *Msg) SetRcode(q *Msg, code int) *Msg { m.SetReply(q); m.Rcode = code; return m }
func (m *Msg) SetEdns0(size uint16, do bool) *Msg {
	o := &OPT{Hdr: RR_Header{Name: ".", Rrtype: TypeOPT, Class: size}}
	if do {
		o.SetDo()
	}
	m.Extra = append(m.Extra, o)
	return m
}
func (m *Msg) IsEdns0() *OPT {
	for _, r := range m.Extra {
		if opt, ok := r.(*OPT); ok {
			return opt
		}
	}
	return nil
}
func (m *Msg) IsTsig() RR {
	for _, r := range m.Extra {
		if r.Header().Rrtype == TypeTSIG {
			return r
		}
	}
	return nil
}
func (r *A) Header() *RR_Header     { return &r.Hdr }
func (r *AAAA) Header() *RR_Header  { return &r.Hdr }
func (r *CNAME) Header() *RR_Header { return &r.Hdr }
func (r *NS) Header() *RR_Header    { return &r.Hdr }
func (r *PTR) Header() *RR_Header   { return &r.Hdr }
func (r *SOA) Header() *RR_Header   { return &r.Hdr }
func (r *MX) Header() *RR_Header    { return &r.Hdr }
func (r *TXT) Header() *RR_Header   { return &r.Hdr }
func (r *SRV) Header() *RR_Header   { return &r.Hdr }
func (r *RawRR) Header() *RR_Header { return &r.Hdr }
func (r *OPT) Header() *RR_Header   { return &r.Hdr }
