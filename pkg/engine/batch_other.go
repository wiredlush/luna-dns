//go:build !linux || (!amd64 && !arm64)

package engine

import "net"

func wrapUDP(c *directUDP) net.PacketConn { return c }
