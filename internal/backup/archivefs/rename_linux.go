//go:build linux

package archivefs

import "golang.org/x/sys/unix"

func renameNoReplace(oldfd int, old string, newfd int, new string) error {
	return unix.Renameat2(oldfd, old, newfd, new, unix.RENAME_NOREPLACE)
}
