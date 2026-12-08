//go:build darwin && cgo

package vault

import "otto/internal/fsidentity"

// Rust std fs::canonicalize calls realpath(path, NULL). EvalSymlinks alone
// retains lookup case on APFS and cannot distinguish spelling aliases from
// separate hardlinks for source rename conflict checks.
func canonicalPlatform(path string) (string, error) {
	return fsidentity.Canonical(path)
}
