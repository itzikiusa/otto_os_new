//go:build !darwin && !linux

package sourceexec

import "os"

func executable(path string) error { _, err := os.Stat(path); return err }
