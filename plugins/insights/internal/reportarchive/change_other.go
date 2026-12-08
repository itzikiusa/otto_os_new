//go:build !linux && !darwin

package reportarchive

import "io/fs"

func sameChangeTime(_, _ fs.FileInfo) bool { return true }
