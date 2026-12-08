//go:build darwin || linux

package vault

import "golang.org/x/sys/unix"

func writtenMetadata(parent int, name, operation string) (int64, int64, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return 0, 0, dbError(operation, err)
	}
	return st.Size, writtenMtime(st.Mtim.Sec, st.Mtim.Nsec), nil
}

func moveAbsoluteNoReplace(from, to string) error {
	return moveNoReplace(unix.AT_FDCWD, from, unix.AT_FDCWD, to)
}
