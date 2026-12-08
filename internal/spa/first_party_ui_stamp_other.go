//go:build !darwin && !linux

package spa

import (
	"errors"
	"os"
)

const fileStampHasInodeCtime = false

type fileStamp struct {
	length  int64
	modSec  int64
	modNsec int64
	mode    os.FileMode
}

type dirStamp struct{}

func statDirStamp(info os.FileInfo) (dirStamp, error) {
	if info == nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return dirStamp{}, errors.New("package directory is not a real directory")
	}
	return dirStamp{}, nil
}

func statFileStamp(info os.FileInfo) (fileStamp, error) {
	if info == nil || !info.Mode().IsRegular() {
		return fileStamp{}, errors.New("package entry is not a regular file")
	}
	mod := info.ModTime()
	return fileStamp{
		length:  info.Size(),
		modSec:  mod.Unix(),
		modNsec: int64(mod.Nanosecond()),
		mode:    info.Mode(),
	}, nil
}
