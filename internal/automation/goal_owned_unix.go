//go:build unix

package automation

import (
	"os"
	"syscall"
)

func writeGoalOwnedPlatform(path string, bytes []byte) error {
	file, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return e
	}
	defer file.Close()
	_, e = file.Write(bytes)
	return e
}
