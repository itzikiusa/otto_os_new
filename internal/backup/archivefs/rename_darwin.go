//go:build darwin

package archivefs

import "golang.org/x/sys/unix"

func renameNoReplace(oldfd int, old string, newfd int, new string) error {
	return unix.RenameatxNp(oldfd, old, newfd, new, unix.RENAME_EXCL)
}
