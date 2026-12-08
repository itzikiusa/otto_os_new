//go:build darwin || linux

package reservedendpoint

import (
	"errors"
	"fmt"
	"net"
)

// ValidateListener proves the kernel state of this original TCP listener. The
// RawConn control fence retains its native descriptor for the observation; no
// descriptor duplicate, bind, listen or accept is performed. Matching Addr()
// metadata or a wrapper callback alone is never listener ownership proof.
func ValidateListener(listener net.Listener, expectedOrigin string) error {
	tcp, ok := listener.(*net.TCPListener)
	if !ok || tcp == nil {
		return errors.New("original TCP listener required")
	}
	raw, err := tcp.SyscallConn()
	if err != nil {
		return fmt.Errorf("original listener descriptor: %w", err)
	}
	var observation error
	if err := raw.Control(func(fd uintptr) { observation = validateSocket(int(fd), expectedOrigin) }); err != nil {
		return fmt.Errorf("original listener observation: %w", err)
	}
	return observation
}
