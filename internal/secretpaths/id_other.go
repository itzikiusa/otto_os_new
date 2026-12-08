//go:build !darwin && !linux

package secretpaths

import "os"

type FileID struct {
	Dev uint64
	Ino uint64
}

func MetadataID(os.FileInfo) *FileID { return nil }
