//go:build !darwin || !cgo

// Package fsidentity resolves existing filesystem paths to their canonical
// spelling for source-compatible path identity, not inode identity.
package fsidentity

import "path/filepath"

// Canonical preserves Vault's existing EvalSymlinks/Abs fallback. Linux's
// normal case-sensitive filesystem spelling matches the source. Darwin CGO=0
// retains this bounded fallback; APFS case-alias parity remains unsupported.
func Canonical(path string) (string, error) {
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(p)
}
