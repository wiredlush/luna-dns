package dns

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"testing/iotest"
	"time"
)

func TestFrameBoundaries(t *testing.T) {
	var wire bytes.Buffer
	for _, n := range []int{12, 255, 256, 65535} {
		if err := writeFrame(&wire, bytes.Repeat([]byte{9}, n)); err != nil {
			t.Fatal(err)
		}
	}
	r := iotest.OneByteReader(&wire)
	for _, n := range []int{12, 255, 256, 65535} {
		b, err := readFrame(r)
		if err != nil || len(b) != n || b[n-1] != 9 {
			t.Fatal(n, len(b), err)
		}
	}
	if _, err := readFrame(r); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	for _, n := range []int{0, 11, 65536} {
		if err := writeFrame(io.Discard, make([]byte, n)); err != ErrBuf {
			t.Fatal(n, err)
		}
	}
	for _, raw := range [][]byte{{0}, {0, 0}, {0, 11}, {0, 12, 1, 2}} {
		if _, err := readFrame(bytes.NewReader(raw)); err == nil {
			t.Fatal("accepted short TCP frame")
		}
	}
}

func TestClientCanceledReadAndReuse(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	conn := &Conn{Conn: a}
	c := Client{Net: "tcp", Timeout: 2 * time.Second}
	q := new(Msg).SetQuestion("loop.test.", TypeA)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := c.ExchangeWithConnContext(ctx, q, conn)
		done <- err
	}()
	b.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := readFrame(b); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	go func() {
		raw, err := readFrame(b)
		if err == nil {
			raw[2] |= 128
			err = writeFrame(b, raw)
		}
		done <- err
	}()
	m, _, err := c.ExchangeWithConn(q, conn)
	if err != nil || m.Id != q.Id || !m.Response {
		t.Fatal(m, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestClientRejectsTCPIDMismatch(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() {
		packet, err := readFrame(b)
		if err == nil {
			packet[2] |= 128
			packet[0] ^= 1
			writeFrame(b, packet)
		}
	}()
	c := Client{Net: "tcp"}
	q := new(Msg).SetQuestion("id.test.", TypeA)
	if _, _, err := c.ExchangeWithConn(q, &Conn{Conn: a}); err != errResponseID {
		t.Fatal(err)
	}
}

func TestUDPClientLimits(t *testing.T) {
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.SetDeadline(time.Now().Add(4 * time.Second))
	done := make(chan error, 1)
	go func() {
		for range 3 {
			var packet [2048]byte
			n, addr, err := peer.ReadFromUDP(packet[:])
			if err != nil {
				done <- err
				return
			}
			packet[2] |= 128
			packet[0] ^= 1
			if _, err = peer.WriteToUDP(packet[:n], addr); err != nil {
				done <- err
				return
			}
			packet[0] ^= 1
			binary.BigEndian.PutUint16(packet[6:], 1)
			off := n
			if packet[11] != 0 {
				off -= 11
				copy(packet[off+524:], packet[off:n])
			}
			copy(packet[off:], []byte{0xc0, 12, 0xff, 0x01, 0, 1, 0, 0, 0, 5, 2, 0})
			if _, err = peer.WriteToUDP(packet[:n+524], addr); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	c := new(Client)
	conn, err := c.Dial(peer.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for i := range 3 {
		q := new(Msg).SetQuestion("size.test.", TypeA)
		if i == 1 {
			q.SetEdns0(1232, false)
		}
		m, _, err := c.ExchangeWithConn(q, conn)
		if i == 1 {
			if err != nil || m.Id != q.Id || len(m.Answer) != 1 {
				t.Fatal(err, m)
			}
		} else if err != ErrBuf {
			t.Fatal(err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
