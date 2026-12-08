package spa

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
)

type stampedDir struct {
	path  string
	stamp dirStamp
}

// APIWorkerAttestation binds one freshly byte-verified first-party "api"
// package worker to the shared FirstPartyPluginUI verifier entry and exact
// canonical directory chain + active.json + manifest + UI manifest + executable
// file identity stamps.
type APIWorkerAttestation struct {
	worker      CachedFirstPartyWorker
	activeStamp stampedFile
	dirStamps   []stampedDir
}

// Executable returns the canonical verified worker binary path.
func (a APIWorkerAttestation) Executable() string {
	return a.worker.Executable()
}

// VersionDir returns the canonical verified package version directory.
func (a APIWorkerAttestation) VersionDir() string {
	if a.worker.entry == nil || a.worker.entry.verified == nil {
		return ""
	}
	return a.worker.entry.verified.PkgDir
}

func lstatFileStampMatches(sf stampedFile) bool {
	if sf.path == "" {
		return false
	}
	info, err := os.Lstat(sf.path)
	if err != nil {
		return false
	}
	cur, err := statFileStamp(info)
	return err == nil && cur == sf.stamp
}

func lstatDirStampMatches(sd stampedDir) bool {
	if sd.path == "" {
		return false
	}
	info, err := os.Lstat(sd.path)
	if err != nil {
		return false
	}
	cur, err := statDirStamp(info)
	return err == nil && cur == sd.stamp
}

func captureCanonicalDirStamps(canonicalRoot, pkgDir string) ([]stampedDir, bool) {
	paths := []string{
		canonicalRoot,
		filepath.Join(canonicalRoot, "api"),
		filepath.Join(canonicalRoot, "api", "versions"),
		pkgDir,
		filepath.Join(pkgDir, "ui"),
	}
	out := make([]stampedDir, 0, len(paths))
	for i := range paths {
		p := paths[i]
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil || resolved != p {
			return nil, false
		}
		info, err := os.Lstat(p)
		if err != nil {
			return nil, false
		}
		st, err := statDirStamp(info)
		if err != nil {
			return nil, false
		}
		out = append(out, stampedDir{path: p, stamp: st})
	}
	return out, true
}

// RecheckCurrent returns true ONLY while the canonical package root, every
// intermediate package directory (non-symlink + dev/ino), active.json,
// otto-plugin.json, ui/manifest.json, worker executable identity/size/mtime/
// ctime/mode, and shared verifier cache entry remain completely unchanged. It
// never falls back to cached authority when any stat, symlink, or verifier
// check is stale.
//
// On Darwin and Linux (where fileStamp captures dev, ino, length, mtime, ctime,
// and mode), this verifies the canonical root once via EvalSymlinks and then
// Lstat-verifies each unique directory and file directly without repeating
// ancestor symlink walks or re-opening active.json twice per warm call,
// finishing with a lock-free verifier cache check and final TOCTOU Lstat on
// active.json and the executable.
func (a APIWorkerAttestation) RecheckCurrent() bool {
	if a.activeStamp.path == "" || a.worker.verifier == nil || a.worker.entry == nil {
		return false
	}
	if !fileStampHasInodeCtime || len(a.dirStamps) == 0 {
		if !a.worker.RecheckForLaunch() {
			return false
		}
		currentActive, err := fileStampAt(a.activeStamp.path)
		return err == nil && currentActive == a.activeStamp.stamp
	}

	f := a.worker.verifier
	absRoot, err := filepath.Abs(f.root)
	if err != nil {
		return false
	}
	canonicalRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil || canonicalRoot != a.worker.entry.canonicalRoot {
		return false
	}
	for i := range a.dirStamps {
		if !lstatDirStampMatches(a.dirStamps[i]) {
			return false
		}
	}
	if !lstatFileStampMatches(a.activeStamp) {
		return false
	}
	stamps := a.worker.entry.stamps
	if len(stamps) == 0 {
		return false
	}
	for i := range stamps {
		if !lstatFileStampMatches(stamps[i]) {
			return false
		}
	}
	if !f.mu.TryLock() {
		return false
	}
	current := f.cache["api"] == a.worker.entry
	f.mu.Unlock()
	if !current {
		return false
	}
	return lstatFileStampMatches(a.activeStamp) && lstatFileStampMatches(a.worker.executable)
}

// VerifyAPIWorkerFresh performs a full uncached byte-level verification of
// `<root>/api/active.json`, `otto-plugin.json` SHA-256, `ui/manifest.json`
// SHA-256, and worker executable SHA-256 against the shared FirstPartyPluginUI
// verifier. Any prior cached "api" entry is evicted first so a failed check
// never falls back to stale cached authority. Call on every new persistent
// worker spawn, retirement, or stale recheck.
func (f *FirstPartyPluginUI) VerifyAPIWorkerFresh() (APIWorkerAttestation, bool) {
	if f == nil || f.root == "" {
		return APIWorkerAttestation{}, false
	}
	absRoot, err := filepath.Abs(f.root)
	if err != nil {
		f.evictCache("api")
		return APIWorkerAttestation{}, false
	}
	canonicalRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		f.evictCache("api")
		return APIWorkerAttestation{}, false
	}

	sl := f.lockForSlug("api")
	sl.Lock()
	defer sl.Unlock()

	// Evict prior cached attestation before fresh byte verification so failed
	// verification never leaves stale cached authority behind.
	f.evictCache("api")

	activePath := filepath.Join(canonicalRoot, "api", "active.json")
	activeRaw, activeStamp, err := readCanonicalBoundedRegularStamped(activePath, firstPartyMaxActivationBytes, false)
	if err != nil {
		return APIWorkerAttestation{}, false
	}
	version, pkgDir, uiRaw, uiSHA, stamps, ok := verifyWorkerActiveUI(canonicalRoot, "api", activeRaw, f.hashHook)
	if !ok || len(stamps) == 0 {
		return APIWorkerAttestation{}, false
	}
	assets, ok := parseVerifiedUIManifestAssets("api", uiRaw)
	if !ok {
		return APIWorkerAttestation{}, false
	}
	dirStamps, ok := captureCanonicalDirStamps(canonicalRoot, pkgDir)
	if !ok {
		return APIWorkerAttestation{}, false
	}
	recheckRaw, recheckStamp, err := readCanonicalBoundedRegularStamped(activePath, firstPartyMaxActivationBytes, false)
	if err != nil || recheckStamp != activeStamp || !bytes.Equal(recheckRaw, activeRaw) || !allStampsCurrent(stamps) {
		return APIWorkerAttestation{}, false
	}
	var selection struct {
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(activeRaw, &selection); err != nil || !validLowerHexSHA256(selection.SHA256) {
		return APIWorkerAttestation{}, false
	}
	exeStamp := stamps[len(stamps)-1]
	verified := &VerifiedActivePluginUI{
		Slug:             "api",
		Version:          version,
		PkgDir:           pkgDir,
		UIManifestRaw:    uiRaw,
		UIManifestSHA256: uiSHA,
		Assets:           assets,
		Worker:           VerifiedFirstPartyWorker{Path: exeStamp.path, SHA256: selection.SHA256},
	}
	activationCopy := append([]byte(nil), activeRaw...)
	entry := &cachedVerifiedPluginUI{
		canonicalRoot: canonicalRoot,
		activation:    activationCopy,
		stamps:        stamps,
		verified:      verified,
	}
	f.storeCache("api", entry)
	return APIWorkerAttestation{
		worker: CachedFirstPartyWorker{
			slug:       "api",
			verifier:   f,
			entry:      entry,
			executable: exeStamp,
		},
		activeStamp: stampedFile{path: activePath, stamp: activeStamp},
		dirStamps:   dirStamps,
	}, true
}
