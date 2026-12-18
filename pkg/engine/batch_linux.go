//go:build linux && (arm64 || amd64)

package engine

import (
	"net"
	"net/netip"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

type multiHeader struct {
	hdr    unix.Msghdr
	length uint32
}

const batchSize = 64

type batchUDP struct {
	*directUDP
	raw                syscall.RawConn
	packets            [batchSize][udpBufferSize]byte
	addresses          [batchSize]unix.RawSockaddrInet4
	iov                [batchSize]unix.Iovec
	incoming, outgoing [batchSize]multiHeader
	pending            [batchSize]int
	events             [batchSize]batchEvent
	next, end          int
	received           int
	readErr            error
}

type batchEvent struct {
	index  int
	name   string
	typ    uint16
	source QuerySource
}

func wrapUDP(c *directUDP) net.PacketConn {
	if !c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Is4() {
		return c
	}
	raw, err := c.SyscallConn()
	if err != nil {
		return c
	}
	b := &batchUDP{directUDP: c, raw: raw}
	for i := range b.packets {
		b.iov[i].Base = &b.packets[i][0]
		b.iov[i].Len = uint64(len(b.packets[i]))
		b.incoming[i].hdr = unix.Msghdr{Name: (*byte)(unsafe.Pointer(&b.addresses[i])), Namelen: unix.SizeofSockaddrInet4, Iov: &b.iov[i], Iovlen: 1}
	}
	return b
}

func (b *batchUDP) receive(fd uintptr) bool {
	for {
		n, _, err := unix.RawSyscall6(unix.SYS_RECVMMSG, fd, uintptr(unsafe.Pointer(&b.incoming[0])), batchSize, unix.MSG_DONTWAIT, 0, 0)
		if err == unix.EINTR {
			continue
		}
		if err == unix.EAGAIN {
			return false
		}
		if err != 0 {
			b.readErr = err
			return true
		}
		b.received = int(n)
		return true
	}
}

func (b *batchUDP) ReadFrom(buf []byte) (int, net.Addr, error) {
	for b.next == b.end {
		for i := 0; i < b.received; i++ {
			b.iov[i].Len = uint64(len(b.packets[i]))
		}
		if err := b.raw.Read(b.receive); err != nil {
			return 0, nil, err
		}
		if b.readErr != nil {
			if b.readErr == unix.ENOSYS {
				return b.directUDP.ReadFrom(buf)
			}
			return 0, nil, b.readErr
		}
		now := time.Now()
		b.next, b.end = 0, 0
		hits := 0
		for i := 0; i < b.received; i++ {
			msg := &b.incoming[i]
			if msg.hdr.Flags&unix.MSG_TRUNC != 0 {
				continue
			}
			size, name, typ, source := b.reader.engine.fastUDP(b.packets[i][:msg.length])
			if size == 0 {
				b.pending[b.end] = i
				b.end++
				continue
			}
			b.iov[i].Len = uint64(size)
			b.outgoing[hits].hdr = msg.hdr
			b.events[hits] = batchEvent{i, name, typ, source}
			hits++
		}
		if hits > 0 {
			b.send(hits, now)
		}
	}
	i := b.pending[b.next]
	b.next++
	a := &b.addresses[i]
	port := int(a.Port>>8 | a.Port<<8)
	return copy(buf, b.packets[i][:b.incoming[i].length]), &net.UDPAddr{IP: net.IPv4(a.Addr[0], a.Addr[1], a.Addr[2], a.Addr[3]), Port: port}, nil
}

func (b *batchUDP) send(count int, now time.Time) {
	sent := 0
	var sendErr error
	err := b.raw.Write(func(fd uintptr) bool {
		for sent < count {
			n, _, errno := unix.RawSyscall6(unix.SYS_SENDMMSG, fd, uintptr(unsafe.Pointer(&b.outgoing[sent])), uintptr(count-sent), unix.MSG_DONTWAIT, 0, 0)
			if errno == unix.EINTR {
				continue
			}

			if errno != 0 {
				sendErr = errno
				return true
			}
			sent += int(n)
		}
		return true
	})
	if err != nil {
		sendErr = err
	}
	for i := 0; i < count; i++ {
		ev := b.events[i]
		a := &b.addresses[ev.index]
		ip := netip.AddrFrom4(a.Addr)
		var failure error
		if i >= sent {
			failure = sendErr
			if sendErr == unix.ENOSYS || sendErr == unix.EAGAIN {
				addr := netip.AddrPortFrom(ip, a.Port>>8|a.Port<<8)
				_, failure = b.WriteToUDPAddrPort(b.packets[ev.index][:b.iov[ev.index].Len], addr)
			}
		}
		b.reader.record(ip, ev.name, ev.typ, ev.source, now, failure)
	}
}
