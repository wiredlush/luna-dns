package dns

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"net"
	"strings"
	"testing"
)

func packetFixture(t testing.TB) []byte {
	t.Helper()
	raw, err := hex.DecodeString("123481800001000200000001" +
		"03666f6f076578616d706c650000010001" +
		"c00c000500010000003c000603626172c010" +
		"c029000100010000002d0004c0000201" +
		"00002904d0000080000007000c0003010203")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestCompressedPacket(t *testing.T) {
	raw := packetFixture(t)
	var m Msg
	if err := m.Unpack(raw); err != nil {
		t.Fatal(err)
	}
	clear(raw)
	if m.Id != 0x1234 || m.Question[0].Name != "foo.example." || m.Answer[0].(*CNAME).Target != "bar.example." || m.Answer[1].Header().Name != "bar.example." || m.Answer[1].(*A).A.String() != "192.0.2.1" {
		t.Fatal(m)
	}
	opt := m.IsEdns0()
	if opt == nil || !opt.Do() || opt.UDPSize() != 1232 || len(opt.Option) != 1 || !bytes.Equal(opt.Option[0].(*EDNS0_LOCAL).Data, []byte{1, 2, 3}) {
		t.Fatal(opt)
	}
	m.Compress = true
	out, err := m.Pack()
	if err != nil || !bytes.Equal(out, packetFixture(t)) {
		t.Fatalf("round-trip %x %v", out, err)
	}
	m.Rcode = 23
	out, err = m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Unpack(out); err != nil || m.Rcode != 23 || !m.IsEdns0().Do() {
		t.Fatal(m, err)
	}
}

func TestOpaqueWireRelay(t *testing.T) {
	raw := packetFixture(t)
	binary.BigEndian.PutUint16(raw[31:], 65280)
	var m Msg
	if err := m.Unpack(raw); err != nil {
		t.Fatal(err)
	}
	clear(raw)
	copyMsg := m.Copy()
	copyMsg.Id++
	copyMsg.Question[0].Name = "FoO.example."
	copyMsg.Answer[1].Header().Ttl = 20
	out, err := copyMsg.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if out[41] != 3 || out[47] != 0xc0 || out[48] != 41 {
		t.Fatalf("broken offsets: %x", out)
	}
	var parsed Msg
	if err = parsed.Unpack(out); err != nil || parsed.Id != 0x1235 || parsed.Question[0].Name != "FoO.example." || parsed.Answer[1].Header().Ttl != 20 || parsed.Answer[1].Header().Name != "bar.example." {
		t.Fatal(err, parsed)
	}
	if !copyMsg.truncateWire(60) || !copyMsg.Truncated || len(copyMsg.Answer) != 0 || copyMsg.IsEdns0() == nil {
		t.Fatal(copyMsg)
	}
	before, err := m.Pack()
	if err != nil || m.Answer[1].Header().Ttl != 45 || m.wireSize() != len(before) || m.Truncated || before[13] != 'f' {
		t.Fatal(m, err)
	}
}

func TestRecords(t *testing.T) {
	m := new(Msg).SetQuestion("www.example.", TypeA)
	m.Response = true
	m.Compress = true
	h := func(typ uint16) RR_Header { return RR_Header{Name: "www.example.", Class: 1, Ttl: 300, Rrtype: typ} }
	m.Answer = []RR{
		&AAAA{Hdr: h(TypeAAAA), AAAA: net.ParseIP("2001:db8::1")},
		&NS{Hdr: h(TypeNS), Ns: "ns1.example."},
		&PTR{Hdr: h(TypePTR), Ptr: "test.example."},
		&SOA{Hdr: h(TypeSOA), Ns: "ns1.example.", Mbox: "hostmaster.example.", Serial: 101, Refresh: 102, Retry: 103, Expire: 104, Minttl: 105},
		&TXT{Hdr: h(TypeTXT), Txt: []string{"x", "", "foo.bar"}},
		&SRV{Hdr: h(TypeSRV), Priority: 1, Weight: 2, Port: 3, Target: "origin.example."},
		&MX{Hdr: h(TypeMX), Preference: 5, Mx: "mail.example."},
	}
	packet, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	var decoded Msg
	if err = decoded.Unpack(packet); err != nil {
		t.Fatal(err)
	}
	decoded.Compress = true
	again, err := decoded.Pack()
	if err != nil || !bytes.Equal(packet, again) {
		t.Fatal(err, decoded)
	}
}

func TestMalformedPacket(t *testing.T) {
	var m Msg
	good := packetFixture(t)
	for i := range good {
		if m.Unpack(good[:i]) == nil {
			t.Fatalf("accepted truncation at byte %d", i)
		}
	}
	for _, tc := range []struct {
		n    int
		data []byte
	}{
		{4, []byte{255, 255}},
		{12, []byte{0xc0, 12}}, {12, []byte{0xc0, 0}}, {12, []byte{0xc0, 16}}, {12, []byte{64}},
		{45, []byte{0xc0, 41}}, {40, []byte{5}}, {58, []byte{3}}, {len(good) - 4, []byte{4}},
	} {
		raw := bytes.Clone(good)
		copy(raw[tc.n:], tc.data)
		if m.Unpack(raw) == nil {
			t.Fatalf("accepted corrupt packet at byte %d", tc.n)
		}
	}
	for _, name := range []string{"a..b.", strings.Repeat("x", 64) + ".", strings.Repeat("abc.", 64), "x\\999."} {
		if _, err := new(Msg).SetQuestion(name, 1).Pack(); err == nil {
			t.Fatal(name)
		}
	}
}

func FuzzCodec(f *testing.F) {
	f.Add(packetFixture(f))
	f.Add([]byte{0, 1, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 1, 0, 1, 46, 0, 0, 1, 0, 1})
	f.Fuzz(func(t *testing.T, data []byte) {
		var m Msg
		if m.Unpack(data) != nil {
			return
		}
		m.Compress = true
		raw, err := m.Pack()
		if err != nil {
			if err == ErrBuf {
				return
			}
			t.Fatal(err)
		}
		var n Msg
		if err = n.Unpack(raw); err != nil || m.MsgHdr != n.MsgHdr || len(m.Question) != len(n.Question) {
			t.Fatal(err)
		}
		for i, q := range m.Question {
			if n.Question[i] != q {
				t.Fatal(q, n.Question[i])
			}
		}
	})
}
