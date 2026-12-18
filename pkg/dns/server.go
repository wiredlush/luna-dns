package dns

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"time"
)

type ResponseWriter interface {
	LocalAddr() net.Addr
	RemoteAddr() net.Addr
	WriteMsg(*Msg) error
	Write([]byte) (int, error)
	Close() error
}

type HandlerFunc func(ResponseWriter, *Msg)

type Reader interface {
	ReadUDP(*net.UDPConn, time.Duration) ([]byte, *SessionUDP, error)
}

type Server struct {
	Addr, Net         string
	Listener          net.Listener
	PacketConn        net.PacketConn
	UDPSize           int
	Handler           HandlerFunc
	NotifyStartedFunc func()
	DecorateReader    func(Reader) Reader

	mu  sync.Mutex
	run *serverState
}

type serverState struct {
	done     chan struct{}
	stopped  chan struct{}
	handlers sync.WaitGroup
	clients  map[net.Conn]struct{}
}

func (s *Server) ListenAndServe() error   { return s.start(true) }
func (s *Server) ActivateAndServe() error { return s.start(false) }

func (s *Server) start(bind bool) error {
	s.mu.Lock()
	if s.run != nil || s.Handler == nil {
		s.mu.Unlock()
		return errors.New("DNS server already running or missing handler")
	}
	if bind {
		var err error
		switch s.Net {
		case "udp", "udp4", "udp6":
			s.PacketConn, err = net.ListenPacket(s.Net, s.Addr)
		case "tcp", "tcp4", "tcp6":
			s.Listener, err = net.Listen(s.Net, s.Addr)
		default:
			err = net.UnknownNetworkError(s.Net)
		}
		if err != nil {
			s.mu.Unlock()
			return err
		}
	}
	if (s.Listener == nil) == (s.PacketConn == nil) {
		s.mu.Unlock()
		return errors.New("DNS server requires exactly one listener")
	}
	if c, ok := s.PacketConn.(*net.UDPConn); ok {
		enableDestination(c)
	}
	r := &serverState{done: make(chan struct{}), stopped: make(chan struct{}), clients: make(map[net.Conn]struct{})}
	s.run = r
	s.mu.Unlock()
	if s.NotifyStartedFunc != nil {
		s.NotifyStartedFunc()
	}
	var err error
	if s.Listener != nil {
		err = s.serveTCP(r)
	} else {
		err = s.serveUDP(r)
	}
	s.mu.Lock()
	select {
	case <-r.stopped:
		err = nil
	default:
		s.stop(r)
	}
	s.mu.Unlock()
	r.handlers.Wait()
	if s.PacketConn != nil {
		s.PacketConn.Close()
	}
	s.mu.Lock()
	s.run = nil
	close(r.done)
	s.mu.Unlock()
	return err
}

func (s *Server) stop(r *serverState) {
	close(r.stopped)
	now := time.Now()
	if s.Listener != nil {
		s.Listener.Close()
	}
	if s.PacketConn != nil {
		s.PacketConn.SetReadDeadline(now)
	}
	for c := range r.clients {
		c.SetReadDeadline(now)
	}
}

func (s *Server) Shutdown() error { return s.ShutdownContext(context.Background()) }
func (s *Server) ShutdownContext(ctx context.Context) error {
	s.mu.Lock()
	r := s.run
	if r == nil {
		s.mu.Unlock()
		return errors.New("DNS server is not running")
	}
	select {
	case <-r.stopped:
	default:
		s.stop(r)
	}
	s.mu.Unlock()
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

const (
	maxTCPClients  = 1024
	maxUDPRequests = 4096
	tcpIdle        = 15 * time.Second
)

func (s *Server) serveTCP(r *serverState) error {
	for {
		c, err := s.Listener.Accept()
		if err != nil {
			return err
		}
		s.mu.Lock()
		if len(r.clients) >= maxTCPClients {
			s.mu.Unlock()
			c.Close()
			continue
		}
		r.clients[c] = struct{}{}
		s.mu.Unlock()
		r.handlers.Go(func() {
			defer func() {
				c.Close()
				s.mu.Lock()
				delete(r.clients, c)
				s.mu.Unlock()
			}()
			w := &serverWriter{stream: c}
			for {
				s.mu.Lock()
				select {
				case <-r.stopped:
					s.mu.Unlock()
					return
				default:
					c.SetReadDeadline(time.Now().Add(tcpIdle))
				}
				s.mu.Unlock()
				packet, err := readFrame(c)
				if err != nil {
					return
				}
				s.dispatch(w, packet)
			}
		})
	}
}

type datagramReader struct{ size int }

func (r datagramReader) ReadUDP(c *net.UDPConn, _ time.Duration) ([]byte, *SessionUDP, error) {
	buf := make([]byte, r.size)
	n, session, err := ReadFromSessionUDP(c, buf)
	if err != nil {
		return nil, nil, err
	}
	return buf[:n], session, nil
}

func (s *Server) serveUDP(r *serverState) error {
	size := s.UDPSize
	if size <= 0 {
		size = 4096
	}
	size = min(65535, max(512, size))
	c, _ := s.PacketConn.(*net.UDPConn)
	var reader Reader = datagramReader{size + 1}
	if s.DecorateReader != nil {
		reader = s.DecorateReader(reader)
	}
	pool := sync.Pool{New: func() any { b := make([]byte, size+1); return &b }}
	slots := make(chan struct{}, maxUDPRequests)
	for {
		var packet []byte
		var remote net.Addr
		var session *SessionUDP
		var err error
		var storage *[]byte
		if c != nil {
			packet, session, err = reader.ReadUDP(c, 0)
			if err == nil {
				remote = session.RemoteAddr()
			}
		} else {
			storage = pool.Get().(*[]byte)
			var n int
			n, remote, err = s.PacketConn.ReadFrom(*storage)
			if err == nil {
				packet = (*storage)[:n]
			}
		}
		if err != nil {
			return err
		}
		if len(packet) > size {
			if storage != nil {
				pool.Put(storage)
			}
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-r.stopped:
			return nil
		}
		r.handlers.Go(func() {
			defer func() {
				if storage != nil {
					pool.Put(storage)
				}
				<-slots
			}()
			s.dispatch(&serverWriter{packet: s.PacketConn, remote: remote, session: session}, packet)
		})
	}
}

func (s *Server) dispatch(w *serverWriter, packet []byte) {
	if len(packet) < 12 || packet[2]&0x80 != 0 {
		return
	}
	var m Msg
	if err := m.Unpack(packet); err != nil || m.Truncated {
		m = Msg{}
		m.Id = binary.BigEndian.Uint16(packet)
		m.Response = true
		m.Rcode = RcodeFormatError
		_ = w.WriteMsg(&m)
		return
	}
	s.Handler(w, &m)
}

type serverWriter struct {
	packet  net.PacketConn
	stream  net.Conn
	remote  net.Addr
	session *SessionUDP
}

func (w *serverWriter) LocalAddr() net.Addr {
	if w.stream != nil {
		return w.stream.LocalAddr()
	}
	return w.packet.LocalAddr()
}
func (w *serverWriter) RemoteAddr() net.Addr {
	if w.stream != nil {
		return w.stream.RemoteAddr()
	}
	return w.remote
}
func (w *serverWriter) Close() error {
	if w.stream != nil {
		return w.stream.Close()
	}
	return nil
}

var replyBuffers = sync.Pool{New: func() any { return new([4096 + 2]byte) }}

func (w *serverWriter) WriteMsg(m *Msg) error {
	buf := replyBuffers.Get().(*[4096 + 2]byte)
	defer replyBuffers.Put(buf)
	p, err := m.PackBuffer(buf[2:])
	if err != nil {
		return err
	}
	if w.stream != nil && len(p) <= len(buf)-2 {
		if err := w.stream.SetWriteDeadline(time.Now().Add(tcpIdle)); err != nil {
			return err
		}
		binary.BigEndian.PutUint16(buf[:], uint16(len(p)))
		return writePacket(w.stream, buf[:len(p)+2])
	}
	_, err = w.Write(p)
	return err
}
func (w *serverWriter) Write(packet []byte) (int, error) {
	if w.stream != nil {
		if err := w.stream.SetWriteDeadline(time.Now().Add(tcpIdle)); err != nil {
			return 0, err
		}
		if err := writeFrame(w.stream, packet); err != nil {
			return 0, err
		}
		return len(packet), nil
	}
	if w.session != nil {
		return WriteToSessionUDP(w.packet.(*net.UDPConn), packet, w.session)
	}
	return w.packet.WriteTo(packet, w.remote)
}
