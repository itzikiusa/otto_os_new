package recap

import (
	"fmt"
	"os"
	"syscall"
)

func statRevision(info os.FileInfo) string {
	s := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d:%d:%d:%d:%d:%d:%d", s.Dev, s.Ino, info.Size(), s.Mtim.Sec, s.Mtim.Nsec, s.Ctim.Sec, s.Ctim.Nsec)
}

func journalIdentity(info os.FileInfo) JournalIdentity {
	s := info.Sys().(*syscall.Stat_t)
	return JournalIdentity{
		Device: uint64(s.Dev), Inode: s.Ino, Bytes: info.Size(),
		ModifiedSec: s.Mtim.Sec, ModifiedNano: s.Mtim.Nsec,
		ChangedSec: s.Ctim.Sec, ChangedNano: s.Ctim.Nsec,
	}
}
