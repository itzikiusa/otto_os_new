//go:build linux

package fsidentity

import (
	"errors"

	"golang.org/x/sys/unix"
)

// SyncAll preserves Vault's Linux fsync behavior and leaves fd owned by caller.
func SyncAll(fd int) error {
	for {
		err := unix.Fsync(fd)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return err
	}
}
