//go:build !unix

package history

import "os"

func openUntracked(root *os.Root, path string) (*os.File, error) {
	return root.Open(path)
}
