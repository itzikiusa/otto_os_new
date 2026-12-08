//go:build linux

package reservedendpoint

import "syscall"

func socketListening(fd int) (bool, error) {
	listening, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_ACCEPTCONN)
	return listening == 1, err
}
