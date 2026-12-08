//go:build !unix

package filecache

import "os"

func setIdentity(*fileStamp, os.FileInfo) {}
func sameFile(a, b fileStamp) bool        { return true }
