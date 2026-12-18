//go:build !linux || (!amd64 && !arm64)

package engine

import (
	"net"

	"github.com/wiredlush/luna-dns/pkg/dns"
)

func wrapReader(c *directUDP) dns.Reader { return c.reader }

func wrapUDP(c *directUDP) net.PacketConn { return c }
