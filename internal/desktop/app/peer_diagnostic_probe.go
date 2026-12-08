//go:build otto_installed_qualification && (darwin || linux)

package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"otto/internal/desktop/bridge"
	"otto/internal/desktopipc"
	"otto/internal/processidentity"
	"syscall"
)

// Instrumented qualification only. Both phase and category have fixed values;
// never format an underlying error, path, identity, credential or wire payload.
func installedPeerDiagnostic(phase uint8, err error) {
	if phase < 1 || phase > 7 {
		phase = 0
	}
	fmt.Fprintf(os.Stderr, "DIAG installed-peer phase=%d category=%s\n", phase, peerDiagnosticCategory(err))
}
func peerDiagnosticCategory(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, bridge.ErrUnauthorized):
		return "native-unauthorized"
	case errors.Is(err, desktopipc.ErrUnauthorized):
		return "ipc-unauthorized"
	case errors.Is(err, desktopipc.ErrProtocol):
		return "ipc-protocol"
	case errors.Is(err, desktopipc.ErrClosed):
		return "ipc-closed"
	case errors.Is(err, processidentity.ErrChanged):
		return "identity-changed"
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return "permission"
	case errors.Is(err, os.ErrNotExist):
		return "not-exist"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "eof"
	case errors.Is(err, net.ErrClosed):
		return "connection-closed"
	default:
		return "other"
	}
}
