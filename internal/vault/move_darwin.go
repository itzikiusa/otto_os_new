//go:build darwin

package vault

import "golang.org/x/sys/unix"

func moveNoReplace(src int, from string, dst int, to string) error {
	return unix.RenameatxNp(src, from, dst, to, unix.RENAME_EXCL)
}
