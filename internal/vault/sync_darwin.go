//go:build darwin

package vault

import "otto/internal/fsidentity"

// Rust std File::sync_all uses F_FULLFSYNC on Apple, without an fsync fallback.
// Keep recovery writeLight's plain fsync distinct from note replacement.
func syncNoteFile(fd int) error { return fsidentity.SyncAll(fd) }
func fullSync(fd uintptr, fcntl func(uintptr, int, int) (int, error)) error {
	return fsidentity.FullSync(fd, fcntl)
}
