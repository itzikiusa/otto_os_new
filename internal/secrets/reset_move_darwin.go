//go:build darwin

package secrets

import "golang.org/x/sys/unix"

// Atomic no-replace preserves a previous same-second orphan generation.
func moveUnreadableNoReplace(from, to string) error {
	return unix.RenameatxNp(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_EXCL)
}
