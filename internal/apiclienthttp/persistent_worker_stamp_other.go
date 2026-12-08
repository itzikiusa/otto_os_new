//go:build !darwin && !linux

package apiclienthttp

import (
	"errors"
	"os"
)

type fileIdentityStamp struct {
	size    int64
	modSec  int64
	modNsec int64
	mode    os.FileMode
}

func statFileIdentityStamp(info os.FileInfo) (fileIdentityStamp, error) {
	if info == nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fileIdentityStamp{}, errors.New("api plugin file must be a regular file")
	}
	mod := info.ModTime()
	return fileIdentityStamp{
		size:    info.Size(),
		modSec:  mod.Unix(),
		modNsec: int64(mod.Nanosecond()),
		mode:    info.Mode(),
	}, nil
}
