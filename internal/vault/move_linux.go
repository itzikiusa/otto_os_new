//go:build linux

package vault

import "golang.org/x/sys/unix"

func moveNoReplace(src int, from string, dst int, to string) error {
	return unix.Renameat2(src, from, dst, to, unix.RENAME_NOREPLACE)
}
