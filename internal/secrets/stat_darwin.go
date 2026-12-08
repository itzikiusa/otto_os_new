package secrets

import (
	"errors"
	"os"
	"syscall"
)

func nativeSignature(info os.FileInfo) (FileSignature, error) {
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return FileSignature{}, errors.New("source stat unavailable")
	}
	return FileSignature{uint64(s.Dev), uint64(s.Ino), s.Size, s.Mtimespec.Sec*1000000000 + s.Mtimespec.Nsec, s.Ctimespec.Sec*1000000000 + s.Ctimespec.Nsec}, nil
}
