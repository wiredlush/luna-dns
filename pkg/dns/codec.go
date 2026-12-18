package dns

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"strings"
)

var (
	errPacket = errors.New("invalid DNS packet")
	errLabel  = errors.New("invalid DNS name")
	errRecord = errors.New("invalid DNS resource record")
)

type wireImage struct {
	data     []byte
	ttl      []int
	question string
}

func (m *Msg) wireSize() int {
	if m.wire == nil {
		return 0
	}
	return len(m.wire.data)
}

func (m *Msg) truncateWire(limit int) bool {
	if m.wire == nil {
		return false
	}
	if len(m.wire.data) > limit {
		opt := m.IsEdns0()
		m.wire = nil
		m.Answer, m.Ns, m.Extra = nil, nil, nil
		m.Truncated = true
		if opt != nil {
			m.Extra = []RR{&OPT{Hdr: opt.Hdr}}
		}
		if m.Len() > limit {
			m.Question = nil
		}
	}
	return true
}

func (m *Msg) Pack() ([]byte, error) { return m.PackBuffer(nil) }

func (m *Msg) PackBuffer(dst []byte) ([]byte, error) {
	if m.Opcode < 0 || m.Opcode > 15 || m.Rcode < 0 || m.Rcode > 4095 || m.Rcode > 15 && m.IsEdns0() == nil {
		return nil, errPacket
	}
	if len(m.Question) > 65535 || len(m.Answer) > 65535 || len(m.Ns) > 65535 || len(m.Extra) > 65535 {
		return nil, errPacket
	}
	if cap(dst) < 12 {
		dst = make([]byte, 12, 512)
	} else {
		dst = dst[:12]
	}
	if m.wire != nil {
		return m.relay(dst)
	}
	putHeader(dst, m)
	w := encoder{buf: dst}
	if m.Compress {
		w.suffix = make(map[string]uint16)
	}
	for _, q := range m.Question {
		if err := w.name(q.Name, true); err != nil {
			return nil, err
		}
		w.u16(q.Qtype)
		w.u16(q.Qclass)
		if len(w.buf) > 65535 {
			return nil, ErrBuf
		}
	}
	for _, section := range [][]RR{m.Answer, m.Ns, m.Extra} {
		for _, rr := range section {
			if err := w.record(rr, m.Rcode); err != nil {
				return nil, err
			}
			if len(w.buf) > 65535 {
				return nil, ErrBuf
			}
		}
	}
	return w.buf, nil
}

func putHeader(out []byte, m *Msg) {
	flags := uint16(m.Opcode)<<11 | uint16(m.Rcode&15)
	if m.Response {
		flags |= 0x8000
	}
	if m.Authoritative {
		flags |= 0x400
	}
	if m.Truncated {
		flags |= 0x200
	}
	if m.RecursionDesired {
		flags |= 0x100
	}
	if m.RecursionAvailable {
		flags |= 0x80
	}
	if m.Zero {
		flags |= 0x40
	}
	if m.AuthenticatedData {
		flags |= 0x20
	}
	if m.CheckingDisabled {
		flags |= 0x10
	}
	binary.BigEndian.PutUint16(out, m.Id)
	binary.BigEndian.PutUint16(out[2:], flags)
	for i, n := range [...]int{len(m.Question), len(m.Answer), len(m.Ns), len(m.Extra)} {
		binary.BigEndian.PutUint16(out[4+2*i:], uint16(n))
	}
}

func (m *Msg) relay(dst []byte) ([]byte, error) {
	image := m.wire
	for i, n := range [...]int{len(m.Question), len(m.Answer), len(m.Ns), len(m.Extra)} {
		if n != int(binary.BigEndian.Uint16(image.data[4+2*i:])) {
			return nil, errPacket
		}
	}
	out := append(dst[:0], image.data...)
	putHeader(out, m)
	if len(m.Question) == 1 && m.Question[0].Name != image.question {
		q := m.Question[0]
		if !strings.EqualFold(q.Name, image.question) {
			return nil, errLabel
		}
		w := encoder{buf: out[:12]}
		if err := w.name(q.Name, false); err != nil {
			return nil, err
		}
		_, end, err := readName(image.data, 12)
		if err != nil || end != len(w.buf) {
			return nil, errLabel
		}
	}
	i := 0
	for _, section := range [][]RR{m.Answer, m.Ns, m.Extra} {
		for _, rr := range section {
			h := rr.Header()
			ttl := h.Ttl
			if h.Rrtype == TypeOPT {
				ttl = ttl&0xffffff | uint32(m.Rcode>>4)<<24
			}
			binary.BigEndian.PutUint32(out[image.ttl[i]:], ttl)
			i++
		}
	}
	return out, nil
}

type encoder struct {
	buf    []byte
	suffix map[string]uint16
}

func (w *encoder) u16(v uint16) { w.buf = binary.BigEndian.AppendUint16(w.buf, v) }
func (w *encoder) u32(v uint32) { w.buf = binary.BigEndian.AppendUint32(w.buf, v) }

func (w *encoder) name(name string, compress bool) error {
	if name == "." || name == "" {
		w.buf = append(w.buf, 0)
		return nil
	}
	size := 1
	for i := 0; i < len(name); {
		if compress && w.suffix != nil {
			if p, ok := w.suffix[name[i:]]; ok {
				w.u16(0xc000 | p)
				return nil
			}
			if len(w.buf) < 0x4000 {
				w.suffix[name[i:]] = uint16(len(w.buf))
			}
		}
		pos := len(w.buf)
		w.buf = append(w.buf, 0)
		for i < len(name) && name[i] != '.' {
			c := name[i]
			i++
			if c == '\\' {
				if i == len(name) {
					return errLabel
				}
				c = name[i]
				i++
				if c >= '0' && c <= '9' && i+1 < len(name) && name[i] >= '0' && name[i] <= '9' && name[i+1] >= '0' && name[i+1] <= '9' {
					v := 100*int(c-'0') + 10*int(name[i]-'0') + int(name[i+1]-'0')
					if v > 255 {
						return errLabel
					}
					c = byte(v)
					i += 2
				}
			}
			if len(w.buf)-pos > 63 {
				return errLabel
			}
			w.buf = append(w.buf, c)
		}
		n := len(w.buf) - pos - 1
		size += n + 1
		if n == 0 || size > 255 {
			return errLabel
		}
		w.buf[pos] = byte(n)
		i++
	}
	w.buf = append(w.buf, 0)
	return nil
}

func (w *encoder) record(rr RR, rcode int) error {
	if rr == nil {
		return errRecord
	}
	h := rr.Header()
	if err := w.name(h.Name, true); err != nil {
		return err
	}
	w.u16(h.Rrtype)
	w.u16(h.Class)
	ttl := h.Ttl
	if h.Rrtype == TypeOPT {
		ttl = ttl&0xffffff | uint32(rcode>>4)<<24
	}
	w.u32(ttl)
	pos := len(w.buf)
	w.u16(0)
	switch r := rr.(type) {
	case *A:
		ip := r.A.To4()
		if ip == nil {
			return errRecord
		}
		w.buf = append(w.buf, ip...)
	case *AAAA:
		ip := r.AAAA.To16()
		if ip == nil {
			return errRecord
		}
		w.buf = append(w.buf, ip...)
	case *SOA:
		if err := w.name(r.Ns, true); err != nil {
			return err
		}
		if err := w.name(r.Mbox, true); err != nil {
			return err
		}
		w.u32(r.Serial)
		w.u32(r.Refresh)
		w.u32(r.Retry)
		w.u32(r.Expire)
		w.u32(r.Minttl)
	case *NS:
		if err := w.name(r.Ns, true); err != nil {
			return err
		}
	case *CNAME:
		if err := w.name(r.Target, true); err != nil {
			return err
		}
	case *PTR:
		if err := w.name(r.Ptr, true); err != nil {
			return err
		}
	case *MX:
		w.u16(r.Preference)
		if err := w.name(r.Mx, true); err != nil {
			return err
		}
	case *SRV:
		w.u16(r.Priority)
		w.u16(r.Weight)
		w.u16(r.Port)
		if err := w.name(r.Target, false); err != nil {
			return err
		}
	case *TXT:
		for _, txt := range r.Txt {
			if len(txt) > 255 {
				return errRecord
			}
			w.buf = append(w.buf, byte(len(txt)))
			w.buf = append(w.buf, txt...)
		}
	case *OPT:
		for _, opt := range r.Option {
			if opt == nil {
				return errRecord
			}
			w.u16(opt.Option())
			var data []byte
			switch v := opt.(type) {
			case *EDNS0_LOCAL:
				data = v.Data
			case *EDNS0_COOKIE:
				var err error
				data, err = hex.DecodeString(v.Cookie)
				if err != nil {
					return errRecord
				}
			default:
				return errRecord
			}
			if len(data) > 65535 {
				return errRecord
			}
			w.u16(uint16(len(data)))
			w.buf = append(w.buf, data...)
		}
	case *RawRR:
		w.buf = append(w.buf, r.Data...)
	default:
		return errRecord
	}
	n := len(w.buf) - pos - 2
	if n > 65535 {
		return ErrBuf
	}
	binary.BigEndian.PutUint16(w.buf[pos:], uint16(n))
	return nil
}

func readName(msg []byte, start int) (string, int, error) {
	var buf [1020]byte
	out := buf[:0]
	pos, end, bound := start, 0, len(msg)
	jumps, size := 0, 1
	for pos < bound {
		n := int(msg[pos])
		pos++
		switch {
		case n == 0:
			if end == 0 {
				end = pos
			}
			if len(out) == 0 {
				return ".", end, nil
			}
			return string(out), end, nil
		case n >= 192:
			if pos >= bound || jumps >= 128 {
				return "", start, errLabel
			}
			next := (n&63)<<8 | int(msg[pos])
			if next < 12 || next >= pos-1 {
				return "", start, errLabel
			}
			if end == 0 {
				end = pos + 1
			}
			bound = pos - 1
			pos = next
			jumps++
		case n <= 63:
			size += n + 1
			if size > 255 || pos+n > bound {
				return "", start, errLabel
			}
			for _, c := range msg[pos : pos+n] {
				switch {
				case c == '.' || c == '\\':
					out = append(out, '\\', c)
				case c <= 32 || c >= 127:
					out = append(out, '\\', '0'+c/100, '0'+c/10%10, '0'+c%10)
				default:
					out = append(out, c)
				}
			}
			out = append(out, '.')
			pos += n
		default:
			return "", start, errLabel
		}
	}
	return "", start, errLabel
}

type decoder struct {
	buf    []byte
	pos    int
	opaque bool
	opt    bool
}

func (d *decoder) name() (string, error) {
	name, end, err := readName(d.buf, d.pos)
	d.pos = end
	return name, err
}

func (m *Msg) Unpack(packet []byte) error {
	if len(packet) < 12 || len(packet) > 65535 {
		return ErrBuf
	}
	flags := binary.BigEndian.Uint16(packet[2:])
	msg := Msg{MsgHdr: MsgHdr{
		Id: binary.BigEndian.Uint16(packet), Response: flags&0x8000 != 0, Opcode: int(flags >> 11 & 15),
		Authoritative: flags&0x400 != 0, Truncated: flags&0x200 != 0, RecursionDesired: flags&0x100 != 0,
		RecursionAvailable: flags&0x80 != 0, Zero: flags&0x40 != 0, AuthenticatedData: flags&0x20 != 0,
		CheckingDisabled: flags&0x10 != 0, Rcode: int(flags & 15),
	}}
	var counts [4]int
	for i := range counts {
		counts[i] = int(binary.BigEndian.Uint16(packet[4+2*i:]))
	}
	if counts[0]*5+(counts[1]+counts[2]+counts[3])*11 > len(packet)-12 {
		return ErrBuf
	}
	d := decoder{buf: packet, pos: 12}
	if counts[0] != 0 {
		msg.Question = make([]Question, counts[0])
	}
	for i := range msg.Question {
		name, err := d.name()
		if err != nil {
			return err
		}
		if d.pos+4 > len(packet) {
			return ErrBuf
		}
		msg.Question[i] = Question{Name: name, Qtype: binary.BigEndian.Uint16(packet[d.pos:]), Qclass: binary.BigEndian.Uint16(packet[d.pos+2:])}
		d.pos += 4
	}
	var local [16]int
	offsets := local[:0]
	for i, section := range [...]*[]RR{&msg.Answer, &msg.Ns, &msg.Extra} {
		if counts[i+1] == 0 {
			continue
		}
		*section = make([]RR, counts[i+1])
		for j := range *section {
			var owner string
			if len(msg.Question) > 0 && d.pos+2 <= len(packet) && binary.BigEndian.Uint16(packet[d.pos:]) == 0xc00c {
				owner = msg.Question[0].Name
				d.pos += 2
			} else {
				var err error
				owner, err = d.name()
				if err != nil {
					return err
				}
			}
			if d.pos+10 > len(packet) {
				return ErrBuf
			}
			b := packet[d.pos:]
			h := RR_Header{Name: owner, Rrtype: binary.BigEndian.Uint16(b), Class: binary.BigEndian.Uint16(b[2:]), Ttl: binary.BigEndian.Uint32(b[4:]), Rdlength: binary.BigEndian.Uint16(b[8:])}
			offsets = append(offsets, d.pos+4)
			d.pos += 10
			if h.Rrtype == TypeOPT {
				if i != 2 || d.opt || owner != "." {
					return errRecord
				}
				d.opt = true
				msg.Rcode |= int(h.Ttl>>24) << 4
			}
			end := d.pos + int(h.Rdlength)
			if end > len(packet) {
				return ErrBuf
			}
			rr, err := d.record(h, end)
			if err != nil {
				return err
			}
			if d.pos != end {
				return errRecord
			}
			(*section)[j] = rr
		}
	}
	if d.pos != len(packet) {
		return errPacket
	}
	if d.opaque {
		image := &wireImage{data: bytes.Clone(packet), ttl: append([]int(nil), offsets...)}
		if len(msg.Question) == 1 {
			image.question = msg.Question[0].Name
		}
		msg.wire = image
	}
	*m = msg
	return nil
}

func (d *decoder) record(h RR_Header, end int) (RR, error) {
	data := d.buf[d.pos:end]
	switch h.Rrtype {
	case TypeA:
		if len(data) != net.IPv4len {
			return nil, errRecord
		}
		d.pos = end
		return &A{Hdr: h, A: net.IP(bytes.Clone(data))}, nil
	case TypeAAAA:
		if len(data) != net.IPv6len {
			return nil, errRecord
		}
		d.pos = end
		return &AAAA{Hdr: h, AAAA: net.IP(bytes.Clone(data))}, nil
	case TypeSOA:
		ns, err := d.name()
		if err != nil {
			return nil, err
		}
		box, err := d.name()
		if err != nil {
			return nil, err
		}
		if end-d.pos != 20 {
			return nil, errRecord
		}
		nums := d.buf[d.pos:end]
		d.pos = end
		return &SOA{Hdr: h, Ns: ns, Mbox: box, Serial: binary.BigEndian.Uint32(nums), Refresh: binary.BigEndian.Uint32(nums[4:]), Retry: binary.BigEndian.Uint32(nums[8:]), Expire: binary.BigEndian.Uint32(nums[12:]), Minttl: binary.BigEndian.Uint32(nums[16:])}, nil
	case TypeNS, TypePTR, TypeCNAME:
		name, err := d.name()
		if err != nil {
			return nil, err
		}
		switch h.Rrtype {
		case TypeNS:
			return &NS{Hdr: h, Ns: name}, nil
		case TypePTR:
			return &PTR{Hdr: h, Ptr: name}, nil
		default:
			return &CNAME{Hdr: h, Target: name}, nil
		}
	case TypeMX:
		if len(data) < 3 {
			return nil, errRecord
		}
		d.pos += 2
		name, err := d.name()
		if err != nil {
			return nil, err
		}
		return &MX{Hdr: h, Preference: binary.BigEndian.Uint16(data), Mx: name}, nil
	case TypeSRV:
		if len(data) < 7 {
			return nil, errRecord
		}
		d.pos += 6
		name, err := d.name()
		if err != nil {
			return nil, err
		}
		return &SRV{Hdr: h, Priority: binary.BigEndian.Uint16(data), Weight: binary.BigEndian.Uint16(data[2:]), Port: binary.BigEndian.Uint16(data[4:]), Target: name}, nil
	case TypeTXT:
		r := &TXT{Hdr: h}
		for len(data) > 0 {
			n := int(data[0])
			data = data[1:]
			if n > len(data) {
				return nil, errRecord
			}
			r.Txt = append(r.Txt, string(data[:n]))
			data = data[n:]
		}
		d.pos = end
		return r, nil
	case TypeOPT:
		opt := &OPT{Hdr: h}
		for len(data) > 0 {
			if len(data) < 4 {
				return nil, errRecord
			}
			code, n := binary.BigEndian.Uint16(data), int(binary.BigEndian.Uint16(data[2:]))
			data = data[4:]
			if n > len(data) {
				return nil, errRecord
			}
			opt.Option = append(opt.Option, &EDNS0_LOCAL{Code: code, Data: bytes.Clone(data[:n])})
			data = data[n:]
		}
		d.pos = end
		return opt, nil
	default:
		d.opaque = true
		d.pos = end
		return &RawRR{Hdr: h, Data: bytes.Clone(data)}, nil
	}
}
