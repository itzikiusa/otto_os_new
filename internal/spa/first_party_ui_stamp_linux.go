//go:build linux

package spa

import (
	"errors"
	"os"
	"syscall"
)

const fileStampHasInodeCtime = true

type fileStamp struct {
	length    int64
	modSec    int64
	modNsec   int64
	dev       uint64
	ino       uint64
	ctimeSec  int64
	ctimeNsec int64
	mode      os.FileMode
}

type dirStamp struct {
	dev uint64
	ino uint64
}

func statDirStamp(info os.FileInfo) (dirStamp, error) {
	if info == nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return dirStamp{}, errors.New("package directory is not a real directory")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return dirStamp{}, errors.New("package directory metadata unavailable")
	}
	return dirStamp{dev: uint64(st.Dev), ino: uint64(st.Ino)}, nil
}

func statFileStamp(info os.FileInfo) (fileStamp, error) {
	if info == nil || !info.Mode().IsRegular() {
		return fileStamp{}, errors.New("package entry is not a regular file")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return fileStamp{}, errors.New("package entry metadata unavailable")
	}
	return fileStamp{
		length:    info.Size(),
		modSec:    int64(st.Mtim.Sec),
		modNsec:   int64(st.Mtim.Nsec),
		dev:       uint64(st.Dev),
		ino:       uint64(st.Ino),
		ctimeSec:  int64(st.Ctim.Sec),
		ctimeNsec: int64(st.Ctim.Nsec),
		mode:      info.Mode(),
	}, nil
}
