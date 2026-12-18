package dns

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"runtime"
	"testing"
	"time"
)

var sampleRequest = []byte{
	0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0,
	4, 't', 'e', 's', 't', 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 0, 0, 1, 0, 1,
}

func serveFixture(t *testing.T, network, addr string, handler HandlerFunc) *Server {
	t.Helper()
	started := make(chan struct{})
	result := make(chan error, 1)
	server := &Server{Net: network, Addr: addr, Handler: handler, NotifyStartedFunc: func() { close(started) }}
	go func() { result <- server.ListenAndServe() }()
	select {
	case <-started:
	case err := <-result:
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = server.Shutdown()
		if err := <-result; err != nil {
			t.Error(err)
		}
	})
	return server
}

func echoQuery(w ResponseWriter, q *Msg) {
	q.Response = true
	_ = w.WriteMsg(q)
}

func TestTCPStreamLifecycle(t *testing.T) {
	s := serveFixture(t, "tcp", "127.0.0.1:0", echoQuery)
	c, err := net.Dial("tcp", s.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	for i := range 5 {
		frame := append([]byte{0, byte(len(sampleRequest))}, sampleRequest...)
		frame[3] = byte(i)
		if _, err := c.Write(frame[:1]); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write(frame[1:]); err != nil {
			t.Fatal(err)
		}
		reply, err := readFrame(c)
		if err != nil || len(reply) < 12 || reply[1] != byte(i) || reply[2]&0x80 == 0 {
			t.Fatal(reply, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.ShutdownContext(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("idle client left open")
	}
}

func TestUDPShutdownDuringReply(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	s := serveFixture(t, "udp", "127.0.0.1:0", func(w ResponseWriter, q *Msg) {
		close(entered)
		<-release
		echoQuery(w, q)
	})
	c, err := net.Dial("udp", s.PacketConn.LocalAddr().String())
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = c.Write(sampleRequest); err != nil {
		close(release)
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("no request")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = s.ShutdownContext(ctx)
	close(release)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var response [512]byte
	n, err := c.Read(response[:])
	if err != nil || n < 12 || response[2]&0x80 == 0 {
		t.Fatal(n, err)
	}
}

func TestWildcardReplies(t *testing.T) {
	for _, network := range []string{"udp", "udp4"} {
		t.Run(network, func(t *testing.T) {
			s := serveFixture(t, network, ":0", echoQuery)
			ip := "127.0.0.1"
			if runtime.GOOS == "linux" {
				ip = "127.0.0.2"
			}
			_, port, _ := net.SplitHostPort(s.PacketConn.LocalAddr().String())
			c, err := net.Dial("udp4", net.JoinHostPort(ip, port))
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(2 * time.Second))
			for _, q := range [][]byte{sampleRequest, sampleRequest[:14]} {
				if _, err := c.Write(q); err != nil {
					t.Fatal(err)
				}
				buf := make([]byte, 512)
				n, err := c.Read(buf)
				if err != nil || n < 12 || binary.BigEndian.Uint16(buf) != 0x1234 || buf[2]&0x80 == 0 {
					t.Fatal(n, err)
				}
				if len(q) == 14 && buf[3]&15 != 1 {
					t.Fatalf("expected FORMERR, got %x", buf[:n])
				}
			}
		})
	}
}

func TestLargeUDPOption(t *testing.T) {
	s := serveFixture(t, "udp", "127.0.0.1:0", echoQuery)
	c, err := net.Dial("udp", s.PacketConn.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	q := append([]byte(nil), sampleRequest...)
	q[11] = 1
	q = append(q, 0, 0, 41, 16, 0, 0, 0, 0, 0, 4, 4, 0, 12, 4, 0)
	q = append(q, make([]byte, 1024)...)
	if _, err = c.Write(q); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	n, err := c.Read(buf)
	if err != nil || n != len(q) || buf[2]&0x80 == 0 || buf[3]&15 != 0 {
		t.Fatal(n, err)
	}
}

func TestIncomingUDPFlags(t *testing.T) {
	s := serveFixture(t, "udp", "127.0.0.1:0", echoQuery)
	c, err := net.Dial("udp", s.PacketConn.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	for i, flags := range []byte{0x81, 0x03, 0x01} {
		q := append([]byte(nil), sampleRequest...)
		q[1] = byte(i)
		q[2] = flags
		if _, err = c.Write(q); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			continue
		}
		buf := make([]byte, 512)
		n, err := c.Read(buf)
		if err != nil || n < 12 || buf[1] != byte(i) || int(buf[3]&15) != 2-i {
			t.Fatal(n, err, buf[:n])
		}
	}
}
