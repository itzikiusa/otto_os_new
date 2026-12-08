//go:build !darwin || !cgo

package vault

import "otto/internal/fsidentity"

// Linux EvalSymlinks/Abs matches the source path spelling on its normal
// case-sensitive filesystems. Darwin CGO=0 retains this bounded fallback, whose
// case-insensitive APFS alias parity is explicitly unsupported/unproven.
func canonicalPlatform(path string) (string, error) {
	return fsidentity.Canonical(path)
}
