//go:build linux && (arm64 || amd64)

package engine

import (
	"bytes"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"github.com/wiredlush/luna-dns/pkg/dns"
	"golang.org/x/sys/unix"
)

type multiHeader struct {
	hdr    unix.Msghdr
	length uint32
}

const batchSize = 64

type batchUDP struct {
	*directUDP
	raw                  syscall.RawConn
	packets              [batchSize][udpBufferSize]byte
	addresses            [batchSize]unix.RawSockaddrInet6
	aux                  [batchSize][128]byte
	wildcard             bool
	lastAux, lastControl []byte
	lastV4               bool
	iov                  [batchSize]unix.Iovec
	incoming, outgoing   [batchSize]multiHeader
	pending              [batchSize]int
	events               [batchSize]batchEvent
	next, end            int
	received             int
	readErr              error
}

type batchEvent struct {
	index  int
	name   string
	typ    uint16
	source QuerySource
}

func wrapUDP(c *directUDP) net.PacketConn {
	if b := newBatch(c, false); b != nil {
		return b
	}
	return c
}

func wrapReader(c *directUDP) dns.Reader {
	if b := newBatch(c, true); b != nil {
		return b
	}
	return c.reader
}

func newBatch(c *directUDP, wildcard bool) *batchUDP {
	raw, err := c.SyscallConn()
	if err != nil {
		return nil
	}
	b := &batchUDP{directUDP: c, raw: raw, wildcard: wildcard}
	for i := range b.packets {
		b.iov[i].Base = &b.packets[i][0]
		b.incoming[i].hdr = unix.Msghdr{Name: (*byte)(unsafe.Pointer(&b.addresses[i])), Iov: &b.iov[i], Iovlen: 1}
		if wildcard {
			b.incoming[i].hdr.Control = &b.aux[i][0]
		}
		b.reset(i)
	}
	return b
}

func (b *batchUDP) reset(i int) {
	b.iov[i].Len = uint64(len(b.packets[i]))
	b.incoming[i].hdr.Namelen = unix.SizeofSockaddrInet6
	if b.wildcard {
		b.incoming[i].hdr.Controllen = uint64(len(b.aux[i]))
	}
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

func (b *batchUDP) ip(i int) netip.Addr {
	a := &b.addresses[i]
	if a.Family == unix.AF_INET {
		return netip.AddrFrom4((*unix.RawSockaddrInet4)(unsafe.Pointer(a)).Addr)
	}
	return netip.AddrFrom16(a.Addr).Unmap()
}

func (b *batchUDP) remote(i int) *net.UDPAddr {
	a := &b.addresses[i]
	addr := netip.AddrPortFrom(b.ip(i), a.Port>>8|a.Port<<8)
	result := net.UDPAddrFromAddrPort(addr)
	if a.Family == unix.AF_INET6 && a.Scope_id != 0 {
		result.Zone = strconv.FormatUint(uint64(a.Scope_id), 10)
	}
	return result
}

func (b *batchUDP) control(i int) []byte {
	oob := b.aux[i][:b.incoming[i].hdr.Controllen]
	is4 := b.ip(i).Is4()
	if is4 != b.lastV4 || !bytes.Equal(b.lastAux, oob) {
		b.lastAux = append(b.lastAux[:0], oob...)
		b.lastControl = dns.UDPReplyControl(is4, oob)
		b.lastV4 = is4
	}
	return b.lastControl
}

func (b *batchUDP) ReadFrom(buf []byte) (int, net.Addr, error) {
	i, err := b.nextPacket()
	if err == unix.ENOSYS {
		return b.directUDP.ReadFrom(buf)
	}
	if err != nil {
		return 0, nil, err
	}
	return copy(buf, b.packets[i][:b.incoming[i].length]), b.remote(i), nil
}

func (b *batchUDP) ReadUDP(conn *net.UDPConn, timeout time.Duration) ([]byte, *dns.SessionUDP, error) {
	i, err := b.nextPacket()
	if err == unix.ENOSYS {
		return b.reader.ReadUDP(conn, timeout)
	}
	if err != nil {
		return nil, nil, err
	}
	msg := &b.incoming[i]
	return slices.Clone(b.packets[i][:msg.length]), dns.NewSessionUDP(b.remote(i), b.control(i)), nil
}

func (b *batchUDP) nextPacket() (int, error) {
	for b.next == b.end {
		for i := 0; i < b.received; i++ {
			b.reset(i)
		}
		if err := b.raw.Read(b.receive); err != nil {
			return 0, err
		}
		if b.readErr != nil {
			return 0, b.readErr
		}
		now := time.Now()
		b.next, b.end = 0, 0
		hits := 0
		for i := 0; i < b.received; i++ {
			msg := &b.incoming[i]
			if msg.hdr.Flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 {
				continue
			}
			size, name, typ, source := b.reader.engine.fastUDP(b.packets[i][:msg.length])
			if size == 0 {
				b.pending[b.end] = i
				b.end++
				continue
			}
			b.iov[i].Len = uint64(size)
			out := &b.outgoing[hits].hdr
			*out = msg.hdr
			if b.wildcard {
				control := b.control(i)
				out.Control = unsafe.SliceData(control)
				out.Controllen = uint64(len(control))
			}
			b.events[hits] = batchEvent{i, name, typ, source}
			hits++
		}
		if hits > 0 {
			b.send(hits, now)
		}
	}
	i := b.pending[b.next]
	b.next++
	return i, nil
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
		ip := b.ip(ev.index)
		var failure error
		if i >= sent {
			failure = sendErr
			if err == nil {
				j := ev.index
				s := dns.NewSessionUDP(b.remote(j), b.control(j))
				_, failure = dns.WriteToSessionUDP(b.UDPConn, b.packets[j][:b.iov[j].Len], s)
			}
		}
		b.reader.record(ip, ev.name, ev.typ, ev.source, now, failure)
	}
}
