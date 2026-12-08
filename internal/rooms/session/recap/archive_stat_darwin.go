package recap

import (
	"fmt"
	"os"
	"syscall"
)

func statRevision(info os.FileInfo) string {
	s := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d:%d:%d:%d:%d:%d:%d", s.Dev, s.Ino, info.Size(), s.Mtimespec.Sec, s.Mtimespec.Nsec, s.Ctimespec.Sec, s.Ctimespec.Nsec)
}

func journalIdentity(info os.FileInfo) JournalIdentity {
	s := info.Sys().(*syscall.Stat_t)
	return JournalIdentity{
		Device: uint64(s.Dev), Inode: s.Ino, Bytes: info.Size(),
		ModifiedSec: s.Mtimespec.Sec, ModifiedNano: s.Mtimespec.Nsec,
		ChangedSec: s.Ctimespec.Sec, ChangedNano: s.Ctimespec.Nsec,
	}
}
