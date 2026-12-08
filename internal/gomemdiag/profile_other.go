//go:build !darwin && !linux

package gomemdiag

import "os"

func fileUID(os.FileInfo) (uint32, bool) { return 0, false }
func currentUID() (uint32, bool)         { return 0, false }
func noFollow() int                      { return 0 }
