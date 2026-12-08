package journal

import (
	"io/fs"
	"syscall"
)

func scanIdentity(info fs.FileInfo) Identity {
	stat := info.Sys().(*syscall.Stat_t)
	return Identity{
		Device: uint64(stat.Dev), Inode: uint64(stat.Ino), Bytes: stat.Size,
		ModifiedSec: stat.Mtim.Sec, ModifiedNano: stat.Mtim.Nsec,
		ChangedSec: stat.Ctim.Sec, ChangedNano: stat.Ctim.Nsec,
	}
}
