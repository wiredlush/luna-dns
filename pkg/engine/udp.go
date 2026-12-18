package engine

import (
	"net"
	"net/netip"
	"time"

	"github.com/wiredlush/luna-dns/pkg/dns"
)

const udpBufferSize = 4096

type udpReader struct {
	dns.Reader
	engine     *Engine
	lastIP     netip.Addr
	client     string
	lastDomain string
}

func (e *Engine) serve(s *dns.Server) error {
	if s.Net != "udp" {
		return s.ListenAndServe()
	}
	s.UDPSize = udpBufferSize
	if e.options.QueryLog {
		return s.ListenAndServe()
	}
	addr, err := net.ResolveUDPAddr("udp", s.Addr)
	if err != nil {
		return err
	}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	r := &udpReader{engine: e}
	if conn.LocalAddr().(*net.UDPAddr).IP.IsUnspecified() {
		s.PacketConn = conn
		s.DecorateReader = func(base dns.Reader) dns.Reader {
			r.Reader = base
			return wrapReader(&directUDP{UDPConn: conn, reader: r})
		}
	} else {
		s.PacketConn = wrapUDP(&directUDP{UDPConn: conn, reader: r})
	}
	return s.ActivateAndServe()
}

type directUDP struct {
	*net.UDPConn
	reader *udpReader
}

func (c *directUDP) ReadFrom(buf []byte) (int, net.Addr, error) {
	for {
		n, addr, err := c.ReadFromUDPAddrPort(buf)
		if err != nil {
			return 0, nil, err
		}
		r := c.reader
		start := time.Now()
		size, name, typ, source := r.engine.fastUDP(buf[:n])
		if size == 0 {
			return n, net.UDPAddrFromAddrPort(addr), nil
		}
		_, err = c.WriteToUDPAddrPort(buf[:size], addr)
		r.record(addr.Addr(), name, typ, source, start, err)
	}
}

func (r *udpReader) ReadUDP(conn *net.UDPConn, timeout time.Duration) ([]byte, *dns.SessionUDP, error) {
	for {
		buf, session, err := r.Reader.ReadUDP(conn, timeout)
		if err != nil {
			return nil, nil, err
		}
		start := time.Now()
		size, name, typ, source := r.engine.fastUDP(buf)
		if size == 0 {
			return buf, session, nil
		}
		_, err = dns.WriteToSessionUDP(conn, buf[:size], session)
		r.record(session.RemoteAddr().(*net.UDPAddr).AddrPort().Addr(), name, typ, source, start, err)
	}
}

func (r *udpReader) record(ip netip.Addr, name string, typ uint16, source QuerySource, start time.Time, err error) {
	e := r.engine
	ip = ip.Unmap()
	if r.lastIP != ip {
		r.lastIP = ip
		r.client = ip.String()
		e.stats.TrackClient(r.client)
	}
	e.stats.TotalQueries.Add(1)
	if r.lastDomain != name {
		e.stats.TrackDomain(name)
		r.lastDomain = name
	}
	switch source {
	case SourceLocal:
		e.stats.CustomQueries.Add(1)
	case SourceBlocked:
		e.stats.BlockedQueries.Add(1)
	case SourceCache:
		e.stats.CacheHits.Add(1)
	}
	if e.observeQuery == nil {
		return
	}
	outcome := "NOERROR"
	if err != nil {
		outcome = "WRITE_ERROR"
	}
	now := time.Now()
	kind := "A"
	if typ == dns.TypeAAAA {
		kind = "AAAA"
	}
	e.observeQuery(QueryObservation{Time: now, Duration: now.Sub(start), Client: r.client, Domain: name, Type: kind, ReplyCode: "NOERROR", Outcome: outcome, Source: source})
}
