//go:build darwin || linux

package httphead

import (
	"errors"
	"net"
	"syscall"
)

const supportsIdleReuse = true

// Poll without consuming bytes or waiting. EOF and unread data both disqualify
// this socket before another request is written.
func idleSocketClean(conn net.Conn) bool {
	tcp, ok := conn.(*net.TCPConn)
	if !ok {
		return false
	}
	raw, err := tcp.SyscallConn()
	if err != nil {
		return false
	}
	var clean bool
	err = raw.Control(func(fd uintptr) {
		var one [1]byte
		_, _, err := syscall.Recvfrom(int(fd), one[:], syscall.MSG_DONTWAIT|syscall.MSG_PEEK)
		clean = errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK)
	})
	return err == nil && clean
}
