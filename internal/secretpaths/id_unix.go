//go:build darwin || linux

package secretpaths

import (
	"os"
	"syscall"
)

type FileID struct {
	Dev uint64
	Ino uint64
}

func MetadataID(info os.FileInfo) *FileID {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return &FileID{uint64(st.Dev), uint64(st.Ino)}
	}
	return nil
}
