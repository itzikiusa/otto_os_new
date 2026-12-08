//go:build darwin

package fsidentity

import (
	"errors"

	"golang.org/x/sys/unix"
)

// SyncAll preserves Rust std File::sync_all on Apple: F_FULLFSYNC, retrying
// interruption and returning an unsupported-command error without fsync fallback.
// The caller retains ownership of fd.
func SyncAll(fd int) error { return FullSync(uintptr(fd), unix.FcntlInt) }

// FullSync is the existing Vault syscall-injection test seam. Production
// callers use SyncAll; this forwarding seam keeps its original assertions
// exercising the single shared implementation without replacing the syscall.
func FullSync(fd uintptr, fcntl func(uintptr, int, int) (int, error)) error {
	for {
		_, err := fcntl(fd, unix.F_FULLFSYNC, 0)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return err
	}
}
