package dns

import (
	"net"
	"strings"
	"testing"
)

func TestCopyOwnsMutableData(t *testing.T) {
	m := new(Msg).SetQuestion("www.example.", TypeA).SetEdns0(1232, true)
	m.Answer = []RR{
		&A{A: net.IP{192, 0, 2, 1}},
		&TXT{Txt: []string{"original"}},
		&RawRR{Data: []byte{5}},
	}
	m.IsEdns0().Option = []EDNS0{&EDNS0_LOCAL{Code: 65001, Data: []byte{7}}}
	c := m.Copy()
	c.Question[0].Name = "changed.example."
	c.Answer[0].(*A).A[0] = 0
	c.Answer[1].(*TXT).Txt[0] = "changed"
	c.Answer[2].(*RawRR).Data[0] = 0
	c.IsEdns0().Option[0].(*EDNS0_LOCAL).Data[0] = 0
	if m.Question[0].Name != "www.example." || m.Answer[0].(*A).A[0] != 192 ||
		m.Answer[1].(*TXT).Txt[0] != "original" || m.Answer[2].(*RawRR).Data[0] != 5 ||
		m.IsEdns0().Option[0].(*EDNS0_LOCAL).Data[0] != 7 {
		t.Fatal("copy changed the original message")
	}
}

func TestTruncateKeepsWholeRRSetOrSignalsRetry(t *testing.T) {
	m := new(Msg).SetQuestion("www.example.", TypeTXT).SetEdns0(1232, true)
	m.Response = true
	for _, v := range []string{"a", "b", "c"} {
		m.Answer = append(m.Answer, &TXT{
			Hdr: RR_Header{Name: "www.example.", Rrtype: TypeTXT, Class: ClassINET},
			Txt: []string{strings.Repeat(v, 200)},
		})
	}
	m.Truncate(1232)
	if m.Truncated || len(m.Answer) != 3 {
		t.Fatal("answer should fit the EDNS limit")
	}
	m.Truncate(512)
	if !m.Truncated || len(m.Answer) != 0 || m.Len() > 512 || len(m.Question) != 1 ||
		m.IsEdns0() == nil || !m.IsEdns0().Do() {
		t.Fatalf("invalid truncated response: %+v", m)
	}
}

func TestSubDomainBoundaries(t *testing.T) {
	for _, tc := range []struct {
		parent, child string
		want          bool
	}{
		{".", "a.example.", true},
		{"example", "EXAMPLE.", true},
		{"example.", "a.Example", true},
		{"example.", "notexample.", false},
		{"example.", "a\\.example.", false},
		{"example.", "a\\\\.example.", true},
	} {
		if got := IsSubDomain(tc.parent, tc.child); got != tc.want {
			t.Errorf("IsSubDomain(%q, %q) = %t", tc.parent, tc.child, got)
		}
	}
}
