//go:build !darwin && !linux

package daemon

import "os"

func openSavedThreadAttachment(_, _, _ string) (*os.File, error) {
	return nil, os.ErrNotExist
}
