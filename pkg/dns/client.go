package dns

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

type Client struct {
	Net     string
	Timeout time.Duration
}

type Conn struct {
	net.Conn
	scratch []byte
}

var errResponseID = errors.New("DNS response ID mismatch")

func (c *Client) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 2 * time.Second
}

func (c *Client) Dial(addr string) (*Conn, error) {
	return c.DialContext(context.Background(), addr)
}

func (c *Client) DialContext(ctx context.Context, addr string) (*Conn, error) {
	network := c.Net
	switch network {
	case "":
		network = "udp"
	case "udp", "udp4", "udp6", "tcp", "tcp4", "tcp6":
	default:
		return nil, net.UnknownNetworkError(network)
	}
	d := net.Dialer{Timeout: c.timeout()}
	conn, err := d.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	return &Conn{Conn: conn}, nil
}

func (c *Client) Exchange(q *Msg, addr string) (*Msg, time.Duration, error) {
	return c.ExchangeContext(context.Background(), q, addr)
}

func (c *Client) ExchangeContext(ctx context.Context, q *Msg, addr string) (*Msg, time.Duration, error) {
	started := time.Now()
	conn, err := c.DialContext(ctx, addr)
	if err != nil {
		return nil, time.Since(started), err
	}
	defer conn.Close()
	return c.exchange(ctx, q, conn, started)
}

func (c *Client) ExchangeWithConn(q *Msg, conn *Conn) (*Msg, time.Duration, error) {
	return c.ExchangeWithConnContext(context.Background(), q, conn)
}

func (c *Client) ExchangeWithConnContext(ctx context.Context, q *Msg, conn *Conn) (*Msg, time.Duration, error) {
	return c.exchange(ctx, q, conn, time.Now())
}

func (c *Client) exchange(ctx context.Context, q *Msg, conn *Conn, started time.Time) (*Msg, time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	deadline := started.Add(c.timeout())
	if limit, ok := ctx.Deadline(); ok && limit.Before(deadline) {
		deadline = limit
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, time.Since(started), err
	}
	if ctx.Done() != nil {
		done := make(chan struct{})
		stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()); close(done) })
		defer func() {
			if !stop() {
				<-done
			}
		}()
	}
	m, err := conn.roundTrip(q)
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return m, time.Since(started), err
}

var datagrams = sync.Pool{New: func() any { return new(Conn) }}

func (c *Conn) ExchangeUntil(q *Msg, deadline time.Time) (*Msg, error) {
	if err := c.SetDeadline(deadline); err != nil {
		return nil, err
	}
	return c.roundTrip(q)
}

func ExchangeUDP(conn *net.UDPConn, q *Msg, deadline time.Time) (*Msg, error) {
	c := datagrams.Get().(*Conn)
	c.Conn = conn
	reply, err := c.ExchangeUntil(q, deadline)
	c.Conn = nil
	if cap(c.scratch) <= 4097 {
		datagrams.Put(c)
	}
	return reply, err
}

func (c *Conn) roundTrip(q *Msg) (*Msg, error) {
	if _, udp := c.Conn.(*net.UDPConn); !udp {
		if err := c.WriteMsg(q); err != nil {
			return nil, err
		}
		m, err := c.ReadMsg()
		if err != nil {
			return nil, err
		}
		if m.Id != q.Id {
			return nil, errResponseID
		}
		return m, nil
	}

	limit := MinMsgSize
	if opt := q.IsEdns0(); opt != nil {
		limit = max(limit, int(opt.UDPSize()))
	}
	buf := c.buffer(limit + 1)
	packet, err := q.PackBuffer(buf)
	if err != nil {
		return nil, err
	}
	if err = writePacket(c.Conn, packet); err != nil {
		return nil, err
	}
	for {
		n, err := c.Read(buf)
		if err != nil {
			return nil, err
		}
		if n < 12 || binary.BigEndian.Uint16(buf) != q.Id {
			continue
		}
		if n > limit {
			return nil, ErrBuf
		}
		return decodePacket(buf[:n])
	}
}

func (c *Conn) buffer(size int) []byte {
	if cap(c.scratch) < size {
		c.scratch = make([]byte, size)
	}
	return c.scratch[:size]
}

func (c *Conn) ReadMsg() (*Msg, error) {
	if _, udp := c.Conn.(*net.UDPConn); udp {
		buf := c.buffer(MaxMsgSize)
		n, err := c.Read(buf)
		if err != nil {
			return nil, err
		}
		return decodePacket(buf[:n])
	}
	data, err := readFrameInto(c.Conn, c.scratch)
	if err != nil {
		return nil, err
	}
	c.scratch = data
	return decodePacket(data)
}

func decodePacket(packet []byte) (*Msg, error) {
	m := new(Msg)
	if err := m.Unpack(packet); err != nil {
		return nil, err
	}
	return m, nil
}

func (c *Conn) WriteMsg(m *Msg) error {
	buf := c.buffer(MinMsgSize + 2)
	data, err := m.PackBuffer(buf[2:])
	if err != nil {
		return err
	}
	if _, udp := c.Conn.(*net.UDPConn); udp {
		return writePacket(c.Conn, data)
	}
	if len(data) <= cap(buf)-2 && len(data) >= 12 && &data[0] == &buf[2] {
		binary.BigEndian.PutUint16(buf, uint16(len(data)))
		return writePacket(c.Conn, buf[:len(data)+2])
	}
	return writeFrame(c.Conn, data)
}

func writePacket(w io.Writer, packet []byte) error {
	n, err := w.Write(packet)
	if err == nil && n != len(packet) {
		return io.ErrShortWrite
	}
	return err
}

func readFrame(r io.Reader) ([]byte, error) {
	return readFrameInto(r, nil)
}
func readFrameInto(r io.Reader, dst []byte) ([]byte, error) {
	var prefix [2]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(prefix[:]))
	if n < 12 {
		return nil, ErrBuf
	}
	if cap(dst) < n {
		dst = make([]byte, n)
	}
	packet := dst[:n]
	if _, err := io.ReadFull(r, packet); err != nil {
		return nil, err
	}
	return packet, nil
}

func writeFrame(w io.Writer, packet []byte) error {
	if len(packet) < 12 || len(packet) > MaxMsgSize {
		return ErrBuf
	}
	frame := make([]byte, len(packet)+2)
	binary.BigEndian.PutUint16(frame, uint16(len(packet)))
	copy(frame[2:], packet)
	return writePacket(w, frame)
}
