//go:build darwin || linux

// Package reservedendpoint retains the original loopback listener selected for
// native adoption. A port/origin string alone never creates listener ownership.
package reservedendpoint

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"syscall"
)

const inheritedEndpointFD = 5

// Lease retains the original bound socket until its owner completes the native
// child handoff or joins a failed child. Duplicate returns a separate transfer
// descriptor, owned by its caller; it never closes/rebinds this listener.
type Lease struct {
	mu       sync.Mutex
	listener *net.TCPListener
	origin   string
	closed   bool
	closeErr error
}

func explicitAddress(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" {
		return "", errors.New("reserved endpoint requires explicit 127.0.0.1:port")
	}
	value, err := strconv.ParseUint(port, 10, 16)
	if err != nil || port != strconv.FormatUint(value, 10) {
		return "", errors.New("reserved endpoint requires a canonical TCP port")
	}
	return net.JoinHostPort(host, port), nil
}

// Reserve binds the requested address exactly once. Port zero is permitted only
// as an explicit caller selection; an occupied configured port never falls back.
func Reserve(ctx context.Context, address string) (*Lease, error) {
	if ctx == nil {
		return nil, errors.New("reserved endpoint lifetime is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	address, err := explicitAddress(address)
	if err != nil {
		return nil, err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", address)
	if err != nil {
		return nil, err
	}
	tcp, ok := listener.(*net.TCPListener)
	if !ok {
		_ = listener.Close()
		return nil, errors.New("reserved endpoint is not TCP")
	}
	actual, ok := tcp.Addr().(*net.TCPAddr)
	if !ok || actual.IP.To4() == nil || !actual.IP.Equal(net.IPv4(127, 0, 0, 1)) || actual.Port <= 0 || actual.Port > 65535 {
		_ = tcp.Close()
		return nil, errors.New("reserved endpoint did not bind actual IPv4 loopback")
	}
	if err := ctx.Err(); err != nil {
		_ = tcp.Close()
		return nil, err
	}
	return &Lease{listener: tcp, origin: "http://" + actual.String()}, nil
}

// Origin is immutable captured metadata from the actual original listener.
func (l *Lease) Origin() string {
	if l == nil {
		return ""
	}
	return l.origin
}

func (l *Lease) Duplicate() (*os.File, error) {
	if l == nil {
		return nil, errors.New("original endpoint lease is required")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.listener == nil {
		return nil, errors.New("original endpoint lease is closed")
	}
	file, err := l.listener.File()
	if err != nil {
		return nil, err
	}
	if err = validateSocket(int(file.Fd()), l.origin); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

// Close releases only the original parent listener. The caller must separately
// close its transfer descriptor and join its original child before relinquishing
// any state that those borrowers use; a saved origin cannot replace that proof.
func (l *Lease) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return l.closeErr
	}
	l.closed = true
	if l.listener != nil {
		l.closeErr = l.listener.Close()
	}
	return l.closeErr
}

// validateSocket checks the kernel descriptor itself, never a status file,
// discovery lookup or page-supplied address. FD3/4 are not inspected or changed.
func validateSocket(fd int, expectedOrigin string) error {
	kind, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_TYPE)
	if err != nil {
		return fmt.Errorf("inherited endpoint socket type: %w", err)
	}
	if kind != syscall.SOCK_STREAM {
		return errors.New("inherited endpoint must be a stream socket")
	}
	listening, err := socketListening(fd)
	if err != nil {
		return fmt.Errorf("inherited endpoint listen state: %w", err)
	}
	if !listening {
		return errors.New("inherited endpoint must already be listening")
	}
	socket, err := syscall.Getsockname(fd)
	if err != nil {
		return fmt.Errorf("inherited endpoint actual address: %w", err)
	}
	actual, ok := socket.(*syscall.SockaddrInet4)
	if !ok || actual.Addr != [4]byte{127, 0, 0, 1} || actual.Port <= 0 || actual.Port > 65535 {
		return errors.New("inherited endpoint must be actual IPv4 loopback TCP")
	}
	origin := "http://127.0.0.1:" + strconv.Itoa(actual.Port)
	if expectedOrigin != origin {
		return errors.New("inherited endpoint differs from original captured API origin")
	}
	return nil
}

// AdoptInherited is used only by the explicit desktop-owned child entrypoint.
// It consumes FD5, validates the original bound stream and captured origin, then
// transfers an independent FileListener duplicate to the child server. Ordinary
// daemon startup must keep its existing non-inherited bind behavior.
func AdoptInherited(expectedOrigin string) (listener net.Listener, err error) {
	syscall.CloseOnExec(inheritedEndpointFD)
	file := os.NewFile(uintptr(inheritedEndpointFD), "original native endpoint")
	if file == nil {
		return nil, errors.New("inherited endpoint descriptor is unavailable")
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			if listener != nil {
				closeErr = errors.Join(closeErr, listener.Close())
				listener = nil
			}
			err = errors.Join(err, closeErr)
		}
	}()
	if err := validateSocket(inheritedEndpointFD, expectedOrigin); err != nil {
		return nil, err
	}
	listener, err = net.FileListener(file)
	if err != nil {
		return nil, fmt.Errorf("adopt original native endpoint: %w", err)
	}
	tcp, ok := listener.(*net.TCPListener)
	if !ok {
		_ = listener.Close()
		return nil, errors.New("adopted endpoint is not TCP")
	}
	if "http://"+tcp.Addr().String() != expectedOrigin {
		_ = tcp.Close()
		return nil, errors.New("adopted endpoint changed from captured origin")
	}
	return tcp, nil
}
