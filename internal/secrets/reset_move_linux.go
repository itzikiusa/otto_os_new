//go:build linux

package secrets

import "golang.org/x/sys/unix"

func moveUnreadableNoReplace(from, to string) error {
	return unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE)
}
