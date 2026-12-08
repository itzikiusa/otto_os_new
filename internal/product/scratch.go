package product

import (
	"github.com/google/uuid"
	"os"
	"otto/internal/sessionmanager"
	"path/filepath"
	"time"
)

const ScratchRoot = "otto-product-scratch"
const ScratchMaxAge = 24 * time.Hour
const scratchSweepEvery = time.Hour

// SessionCWD receives the actual host temp directory explicitly, allowing
// isolated hosts/tests without consulting or writing another user's profile.
// Only the shared-temp fallback changes; a real story cwd remains verbatim.
// Creation is best effort as in source: return the unique desired path on error.
func SessionCWD(requested, tempDir string) string {
	a, ae := filepath.EvalSymlinks(requested)
	b, be := filepath.EvalSymlinks(tempDir)
	shared := filepath.Clean(requested) == filepath.Clean(tempDir)
	if ae == nil && be == nil {
		aa, aae := filepath.Abs(a)
		bb, bbe := filepath.Abs(b)
		if aae == nil && bbe == nil {
			shared = aa == bb
		} else {
			shared = filepath.Clean(a) == filepath.Clean(b)
		}
	}
	if !shared {
		return requested
	}
	unique := filepath.Join(tempDir, ScratchRoot, uuid.NewString())
	_ = os.MkdirAll(unique, 0755)
	return unique
}
func TrustSessionCWD(trust *sessionmanager.TrustStore, provider, cwd, tempDir string) error {
	return trust.Ensure(provider, sessionmanager.ScratchTrustTarget(provider, filepath.Join(tempDir, ScratchRoot), cwd))
}

// SweepStaleScratch is blocking and best effort. Runtime callers must invoke it
// through their owned worker after obtaining actual unarchived session cwds;
// failure to obtain that keep set must skip the sweep entirely.
func SweepStaleScratch(root string, maxAge time.Duration, keep map[string]struct{}) {
	entries, e := os.ReadDir(root)
	if e != nil {
		return
	}
	now := time.Now()
	for _, entry := range entries {
		path := filepath.Join(root, entry.Name())
		if _, live := keep[path]; live {
			continue
		}
		info, e := entry.Info()
		if e != nil {
			continue
		}
		modified := info.ModTime()
		if !modified.After(now) && now.Sub(modified) > maxAge {
			_ = os.RemoveAll(path)
		}
	}
}
