//go:build linux

package apiclienthttp

import (
	"errors"
	"os"
	"syscall"
)

type fileIdentityStamp struct {
	size      int64
	modSec    int64
	modNsec   int64
	dev       uint64
	ino       uint64
	ctimeSec  int64
	ctimeNsec int64
	mode      os.FileMode
}

func statFileIdentityStamp(info os.FileInfo) (fileIdentityStamp, error) {
	if info == nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fileIdentityStamp{}, errors.New("api plugin file must be a regular file")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return fileIdentityStamp{}, errors.New("api plugin file metadata unavailable")
	}
	return fileIdentityStamp{
		size:      info.Size(),
		modSec:    int64(st.Mtim.Sec),
		modNsec:   int64(st.Mtim.Nsec),
		dev:       uint64(st.Dev),
		ino:       uint64(st.Ino),
		ctimeSec:  int64(st.Ctim.Sec),
		ctimeNsec: int64(st.Ctim.Nsec),
		mode:      info.Mode(),
	}, nil
}
