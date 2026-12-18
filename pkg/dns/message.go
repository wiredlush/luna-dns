package dns

import "slices"

func (m *Msg) Copy() *Msg {
	out := *m
	out.Question = slices.Clone(m.Question)
	out.Answer = cloneSection(m.Answer)
	out.Ns = cloneSection(m.Ns)
	out.Extra = cloneSection(m.Extra)
	return &out
}

func cloneSection(records []RR) []RR {
	if len(records) == 0 {
		return nil
	}
	out := make([]RR, len(records))
	for i, r := range records {
		switch v := r.(type) {
		case *A:
			x := *v
			x.A = slices.Clone(x.A)
			out[i] = &x
		case *AAAA:
			x := *v
			x.AAAA = slices.Clone(x.AAAA)
			out[i] = &x
		case *NS:
			x := *v
			out[i] = &x
		case *PTR:
			x := *v
			out[i] = &x
		case *CNAME:
			x := *v
			out[i] = &x
		case *MX:
			x := *v
			out[i] = &x
		case *SOA:
			x := *v
			out[i] = &x
		case *SRV:
			x := *v
			out[i] = &x
		case *TXT:
			x := *v
			x.Txt = slices.Clone(x.Txt)
			out[i] = &x
		case *RawRR:
			x := *v
			x.Data = slices.Clone(x.Data)
			out[i] = &x
		case *OPT:
			x := *v
			x.Option = make([]EDNS0, len(v.Option))
			for j, opt := range v.Option {
				switch o := opt.(type) {
				case *EDNS0_LOCAL:
					a := *o
					a.Data = slices.Clone(a.Data)
					x.Option[j] = &a
				case *EDNS0_COOKIE:
					a := *o
					x.Option[j] = &a
				}
			}
			out[i] = &x
		}
	}
	return out
}

func (m *Msg) Len() int {
	if n := m.wireSize(); n > 0 {
		return n
	}
	buf := replyBuffers.Get().(*[4096 + 2]byte)
	defer replyBuffers.Put(buf)
	p, err := m.PackBuffer(buf[2:])
	if err != nil {
		return MaxMsgSize + 1
	}
	return len(p)
}

func (m *Msg) Truncate(limit int) {
	limit = max(MinMsgSize, limit)
	if m.truncateWire(limit) {
		return
	}
	if len(m.Question) == 1 && len(m.Answer) <= 1 && len(m.Ns)+len(m.Extra) == 0 {
		size := 12 + len(m.Question[0].Name) + 2 + 4
		if len(m.Answer) == 0 && size <= limit {
			return
		}
		if len(m.Answer) == 1 {
			switch rr := m.Answer[0].(type) {
			case *A, *AAAA:
				if size+len(rr.Header().Name)+2+10+16 <= limit {
					return
				}
			}
		}
	}
	m.Compress = true
	if m.Len() <= limit {
		return
	}
	opt := m.IsEdns0()
	m.Answer, m.Ns, m.Extra = nil, nil, nil
	m.Truncated = true
	if opt != nil {
		m.Extra = []RR{&OPT{Hdr: opt.Hdr}}
	}
	if m.Len() > limit {
		m.Question = nil
	}
}
