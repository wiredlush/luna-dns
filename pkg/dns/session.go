package dns

import (
	"net"

	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

type SessionUDP struct {
	remote  *net.UDPAddr
	control []byte
}

func (s *SessionUDP) RemoteAddr() net.Addr { return s.remote }

func enableDestination(c *net.UDPConn) {
	local := c.LocalAddr().(*net.UDPAddr)
	if !local.IP.IsUnspecified() {
		return
	}
	_ = ipv4.NewPacketConn(c).SetControlMessage(ipv4.FlagDst, true)
	if local.IP.To4() == nil {
		_ = ipv6.NewPacketConn(c).SetControlMessage(ipv6.FlagDst|ipv6.FlagInterface, true)
	}
}

func ReadFromSessionUDP(c *net.UDPConn, buf []byte) (int, *SessionUDP, error) {
	var aux [128]byte
	n, size, _, remote, err := c.ReadMsgUDP(buf, aux[:])
	if err != nil {
		return 0, nil, err
	}
	session := &SessionUDP{remote: remote}
	if size > 0 {
		if remote.IP.To4() != nil {
			var info ipv4.ControlMessage
			if info.Parse(aux[:size]) == nil && info.Dst.To4() != nil {
				session.control = (&ipv4.ControlMessage{Src: info.Dst}).Marshal()
			}
		} else {
			var info ipv6.ControlMessage
			if info.Parse(aux[:size]) == nil && info.Dst != nil {
				session.control = (&ipv6.ControlMessage{Src: info.Dst, IfIndex: info.IfIndex}).Marshal()
			}
		}
	}
	return n, session, nil
}

func WriteToSessionUDP(c *net.UDPConn, buf []byte, s *SessionUDP) (int, error) {
	if len(s.control) == 0 {
		return c.WriteToUDP(buf, s.remote)
	}
	n, _, err := c.WriteMsgUDP(buf, s.control, s.remote)
	return n, err
}
