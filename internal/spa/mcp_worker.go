package spa

import (
	"bytes"
	"encoding/json"
	"path/filepath"
)

// CachedMCPWorker carries the installed package verifier's exact executable
// stamp. It does not verify or load a cold package on the request path.
type CachedMCPWorker = CachedFirstPartyWorker

// CachedFirstPartyWorker carries the verified active executable's launch stamp.
type CachedFirstPartyWorker struct {
	slug       string
	verifier   *FirstPartyPluginUI
	entry      *cachedVerifiedPluginUI
	executable stampedFile
}

func (f *FirstPartyPluginUI) TryCachedMCPWorker(digest string) (CachedMCPWorker, bool) {
	return f.tryCachedWorker("mcp", digest)
}

// TryCachedGitHistoryWorker requires an already verified Git package selection.
func (f *FirstPartyPluginUI) TryCachedGitHistoryWorker(digest string) (CachedFirstPartyWorker, bool) {
	return f.tryCachedWorker("git", digest)
}

func (f *FirstPartyPluginUI) tryCachedWorker(slug, digest string) (CachedFirstPartyWorker, bool) {
	if f == nil || !f.mu.TryLock() {
		return CachedMCPWorker{}, false
	}
	entry := f.cache[slug]
	f.mu.Unlock()
	if entry == nil {
		return CachedMCPWorker{}, false
	}
	var selection struct {
		Asset  string `json:"asset"`
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(entry.activation, &selection); err != nil ||
		selection.Asset == "" || selection.SHA256 != digest || !validLowerHexSHA256(digest) {
		return CachedMCPWorker{}, false
	}
	// ResolveActive already checked the protocol, ABI, executable name, and
	// digest against the package manifest. A UI-only proof has no worker stamp.
	executable := filepath.Join(entry.verified.PkgDir, selection.Asset)
	for _, stamp := range entry.stamps {
		if stamp.path == executable {
			return CachedFirstPartyWorker{slug: slug, verifier: f, entry: entry, executable: stamp}, true
		}
	}
	return CachedMCPWorker{}, false
}

func (w CachedFirstPartyWorker) Executable() string { return w.executable.path }

// RecheckForLaunch declines a republished cache entry, a changed selector or
// a changed file. No verifier mutex is held during a filesystem operation.
// Call immediately before launching the executable by path.
func (w CachedFirstPartyWorker) RecheckForLaunch() bool {
	return w.recheck(allStampsCurrent)
}

func (w CachedFirstPartyWorker) recheck(checkStamps func([]stampedFile) bool) bool {
	f := w.verifier
	if f == nil {
		return false
	}
	root, err := filepath.Abs(f.root)
	if err != nil {
		return false
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil || root != w.entry.canonicalRoot {
		return false
	}
	marker := filepath.Join(root, w.slug, "active.json")
	matchesSelector := func() bool {
		raw, _, err := readCanonicalBoundedRegularStamped(marker, firstPartyMaxActivationBytes, false)
		return err == nil && bytes.Equal(w.entry.activation, raw)
	}
	if !matchesSelector() || !checkStamps(w.entry.stamps) || !matchesSelector() || !f.mu.TryLock() {
		return false
	}
	current := f.cache[w.slug] == w.entry
	f.mu.Unlock()
	if !current {
		return false
	}
	stamp, err := fileStampAt(w.executable.path)
	return err == nil && stamp == w.executable.stamp
}
