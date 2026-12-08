//go:build darwin || linux

package ownedchild

import (
	"os"
	"runtime"
	"syscall"
)

// NewPeerDirectory allocates a private socket parent without changing TMPDIR.
// The endpoint remains subject to the platform's actual sockaddr_un capacity.
func NewPeerDirectory() (string, error) {
	fallback := "/tmp"
	if runtime.GOOS == "darwin" {
		fallback = "/private/tmp"
	}
	return allocatePeerDirectory(os.TempDir(), fallback, len(syscall.RawSockaddrUnix{}.Path), os.MkdirTemp, os.Remove)
}
