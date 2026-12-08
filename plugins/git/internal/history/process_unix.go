//go:build unix

package history

import (
	"os"
	"syscall"
)

func openUntracked(root *os.Root, path string) (*os.File, error) {
	return root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
