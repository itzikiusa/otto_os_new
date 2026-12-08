package journal

import (
	"io/fs"
	"syscall"
)

func scanIdentity(info fs.FileInfo) Identity {
	stat := info.Sys().(*syscall.Stat_t)
	return Identity{
		Device: uint64(stat.Dev), Inode: uint64(stat.Ino), Bytes: stat.Size,
		ModifiedSec: stat.Mtimespec.Sec, ModifiedNano: stat.Mtimespec.Nsec,
		ChangedSec: stat.Ctimespec.Sec, ChangedNano: stat.Ctimespec.Nsec,
	}
}
