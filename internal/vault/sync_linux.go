//go:build linux

package vault

import "otto/internal/fsidentity"

func syncNoteFile(fd int) error {
	return fsidentity.SyncAll(fd)
}
