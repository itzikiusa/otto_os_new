//go:build darwin

package reservedendpoint

import "golang.org/x/sys/unix"

// Public Darwin SDK netinet/tcp_fsm.h defines TCPS_LISTEN as 1. The public
// TCP_CONNECTION_INFO option copies the socket's actual TCP state without
// accepting a queued connection or changing the listener. SO_ACCEPTCONN is a
// socket flag in the SDK, but getsockopt rejects it on the qualified macOS27.
const darwinTCPStateListen = 1

func socketListening(fd int) (bool, error) {
	info, err := unix.GetsockoptTCPConnectionInfo(fd, unix.IPPROTO_TCP, unix.TCP_CONNECTION_INFO)
	if err != nil {
		return false, err
	}
	return info.State == darwinTCPStateListen, nil
}
