package spa

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestAPIWorkerAttestationFreshHashReuseTamperSymlinkAndStaleCache(t *testing.T) {
	root := t.TempDir()
	const v1 = "v0.9.6-rc.7"
	const v2 = "v0.9.6-rc.77"
	writeVerifiedWorkerFixture(t, root, "api", v1, map[string][]byte{"api.mjs": []byte("export default null")})

	packages := NewFirstPartyPluginUI(root)
	var hashes atomic.Int32
	packages.hashHook = func(string) { hashes.Add(1) }

	// 1. Pre-warmed UI cache MUST NOT skip full byte hash on VerifyAPIWorkerFresh (spawn).
	if _, ok := packages.ResolveActive("api"); !ok || hashes.Load() != 1 {
		t.Fatalf("expected ResolveActive cold warm to hash once, got hashes=%d", hashes.Load())
	}
	att1, ok := packages.VerifyAPIWorkerFresh()
	if !ok {
		t.Fatal("VerifyAPIWorkerFresh failed on valid api worker package")
	}
	if hashes.Load() != 2 {
		t.Fatalf("VerifyAPIWorkerFresh must re-hash executable bytes on spawn even when UI cache was warm; hashes=%d", hashes.Load())
	}
	if att1.Executable() == "" || att1.VersionDir() == "" {
		t.Fatalf("incomplete attestation: exe=%q dir=%q", att1.Executable(), att1.VersionDir())
	}

	// 2. Warm RecheckCurrent succeeds with ZERO extra byte hashes and coexists with UI ResolveActive.
	for i := 0; i < 5; i++ {
		if !att1.RecheckCurrent() {
			t.Fatalf("warm RecheckCurrent %d unexpectedly failed", i)
		}
	}
	if _, ok := packages.ResolveActive("api"); !ok {
		t.Fatal("warm ResolveActive failed while attestation active")
	}
	if !att1.RecheckCurrent() {
		t.Fatal("warm ResolveActive must not invalidate unchanged attestation")
	}
	if hashes.Load() != 2 {
		t.Fatalf("warm RecheckCurrent + ResolveActive must not re-hash binary bytes; hashes=%d", hashes.Load())
	}

	// 3. Busy verifier mutex must fail closed (never fall back to cached authority).
	packages.mu.Lock()
	busyOK := att1.RecheckCurrent()
	packages.mu.Unlock()
	if busyOK {
		t.Fatal("RecheckCurrent must fail closed when verifier mutex is busy")
	}

	// 4. Same-size + mtime-forged tamper on executable is caught via ctime, evicts cache, fails closed.
	exePath := att1.Executable()
	origBytes, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatal(err)
	}
	origInfo, err := os.Lstat(exePath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := append([]byte(nil), origBytes...)
	tampered[0] ^= 0xFF
	time.Sleep(2 * time.Millisecond)
	if err := os.WriteFile(exePath, tampered, origInfo.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(exePath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	if att1.RecheckCurrent() {
		t.Fatal("same-size + mtime-forged executable overwrite must invalidate RecheckCurrent via ctime")
	}
	if _, ok := packages.VerifyAPIWorkerFresh(); ok {
		t.Fatal("VerifyAPIWorkerFresh must reject tampered executable bytes")
	}
	packages.mu.Lock()
	cachedAfterTamper := packages.cache["api"]
	packages.mu.Unlock()
	if cachedAfterTamper != nil {
		t.Fatal("failed VerifyAPIWorkerFresh must leave verifier cache evicted")
	}

	// Restore valid executable and re-attest.
	if err := os.WriteFile(exePath, origBytes, origInfo.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	att2, ok := packages.VerifyAPIWorkerFresh()
	if !ok || !att2.RecheckCurrent() {
		t.Fatal("restored valid package should re-attest cleanly")
	}

	// 5. Mode-only chmod change invalidates RecheckCurrent.
	if err := os.Chmod(exePath, 0644); err != nil {
		t.Fatal(err)
	}
	if att2.RecheckCurrent() {
		t.Fatal("chmod change on executable must invalidate RecheckCurrent")
	}
	if err := os.Chmod(exePath, 0755); err != nil {
		t.Fatal(err)
	}
	att3, ok := packages.VerifyAPIWorkerFresh()
	if !ok || !att3.RecheckCurrent() {
		t.Fatal("re-attestation after chmod restore failed")
	}

	// 6. Atomic rewrite of active.json with IDENTICAL bytes (new inode/ctime) invalidates RecheckCurrent.
	activePath := filepath.Join(root, "api", "active.json")
	activeBytes, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	activeTmp := activePath + ".rewrite"
	if err := os.WriteFile(activeTmp, activeBytes, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(activeTmp, activePath); err != nil {
		t.Fatal(err)
	}
	if att3.RecheckCurrent() {
		t.Fatal("atomic rewrite of active.json must invalidate RecheckCurrent via activeStamp")
	}
	att4, ok := packages.VerifyAPIWorkerFresh()
	if !ok || !att4.RecheckCurrent() {
		t.Fatal("fresh attestation after active.json rewrite failed")
	}

	// 7. Valid version replacement invalidates old attestation and freshly verifies new version.
	hashesBeforeUpgrade := hashes.Load()
	writeVerifiedWorkerFixture(t, root, "api", v2, map[string][]byte{"api.mjs": []byte("export default null")})
	if att4.RecheckCurrent() {
		t.Fatal("old attestation must fail after version switch to v2")
	}
	att5, ok := packages.VerifyAPIWorkerFresh()
	if !ok || !att5.RecheckCurrent() {
		t.Fatal("VerifyAPIWorkerFresh failed on valid v2 replacement")
	}
	if hashes.Load() != hashesBeforeUpgrade+1 {
		t.Fatalf("expected exactly 1 fresh hash on v2 replacement, before=%d after=%d", hashesBeforeUpgrade, hashes.Load())
	}
	if att5.VersionDir() == att4.VersionDir() {
		t.Fatalf("expected distinct version dir after upgrade, both %q", att5.VersionDir())
	}

	// 8. Symlink swaps on executable, otto-plugin.json, and active.json fail closed.
	decoyDir := t.TempDir()
	decoyFile := filepath.Join(decoyDir, "decoy")
	if err := os.WriteFile(decoyFile, []byte("decoy"), 0755); err != nil {
		t.Fatal(err)
	}
	v2Exe := att5.Executable()
	v2ExeBytes, err := os.ReadFile(v2Exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(v2Exe); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(decoyFile, v2Exe); err != nil {
		t.Fatal(err)
	}
	if att5.RecheckCurrent() {
		t.Fatal("symlinked executable must fail RecheckCurrent")
	}
	if _, ok := packages.VerifyAPIWorkerFresh(); ok {
		t.Fatal("symlinked executable must fail VerifyAPIWorkerFresh")
	}
	_ = os.Remove(v2Exe)
	if err := os.WriteFile(v2Exe, v2ExeBytes, 0755); err != nil {
		t.Fatal(err)
	}
	att6, ok := packages.VerifyAPIWorkerFresh()
	if !ok || !att6.RecheckCurrent() {
		t.Fatal("restore after executable symlink test failed")
	}

	v2Manifest := filepath.Join(att6.VersionDir(), "otto-plugin.json")
	v2ManifestBytes, err := os.ReadFile(v2Manifest)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(v2Manifest)
	if err := os.Symlink(decoyFile, v2Manifest); err != nil {
		t.Fatal(err)
	}
	if att6.RecheckCurrent() {
		t.Fatal("symlinked otto-plugin.json must fail RecheckCurrent")
	}
	if _, ok := packages.VerifyAPIWorkerFresh(); ok {
		t.Fatal("symlinked otto-plugin.json must fail VerifyAPIWorkerFresh")
	}
	_ = os.Remove(v2Manifest)
	if err := os.WriteFile(v2Manifest, v2ManifestBytes, 0644); err != nil {
		t.Fatal(err)
	}
	att7, ok := packages.VerifyAPIWorkerFresh()
	if !ok || !att7.RecheckCurrent() {
		t.Fatal("restore after manifest symlink test failed")
	}

	v2ActiveBytes, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(activePath)
	if err := os.Symlink(decoyFile, activePath); err != nil {
		t.Fatal(err)
	}
	if att7.RecheckCurrent() {
		t.Fatal("symlinked active.json must fail RecheckCurrent")
	}
	if _, ok := packages.VerifyAPIWorkerFresh(); ok {
		t.Fatal("symlinked active.json must fail VerifyAPIWorkerFresh")
	}
	_ = os.Remove(activePath)
	if err := os.WriteFile(activePath, v2ActiveBytes, 0644); err != nil {
		t.Fatal(err)
	}
	att8, ok := packages.VerifyAPIWorkerFresh()
	if !ok || !att8.RecheckCurrent() {
		t.Fatal("restore after active.json symlink test failed")
	}

	v2UIManifest := filepath.Join(att8.VersionDir(), "ui", "manifest.json")
	v2UIManifestBytes, err := os.ReadFile(v2UIManifest)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(v2UIManifest)
	if err := os.Symlink(decoyFile, v2UIManifest); err != nil {
		t.Fatal(err)
	}
	if att8.RecheckCurrent() {
		t.Fatal("symlinked ui/manifest.json must fail RecheckCurrent")
	}
	if _, ok := packages.VerifyAPIWorkerFresh(); ok {
		t.Fatal("symlinked ui/manifest.json must fail VerifyAPIWorkerFresh")
	}
	_ = os.Remove(v2UIManifest)
	if err := os.WriteFile(v2UIManifest, v2UIManifestBytes, 0644); err != nil {
		t.Fatal(err)
	}

	// Symlinked root dir pointing to root A then switched to root B invalidates canonicalRoot.
	rootA := t.TempDir()
	rootB := t.TempDir()
	writeVerifiedWorkerFixture(t, rootA, "api", v1, map[string][]byte{"api.mjs": []byte("export default null")})
	writeVerifiedWorkerFixture(t, rootB, "api", v1, map[string][]byte{"api.mjs": []byte("export default null")})
	linkRoot := filepath.Join(t.TempDir(), "plugins-link")
	if err := os.Symlink(rootA, linkRoot); err != nil {
		t.Fatal(err)
	}
	linkPackages := NewFirstPartyPluginUI(linkRoot)
	attLink, ok := linkPackages.VerifyAPIWorkerFresh()
	if !ok || !attLink.RecheckCurrent() {
		t.Fatal("initial attestation through symlink root failed")
	}
	_ = os.Remove(linkRoot)
	if err := os.Symlink(rootB, linkRoot); err != nil {
		t.Fatal(err)
	}
	if attLink.RecheckCurrent() {
		t.Fatal("redirected root symlink must invalidate RecheckCurrent via canonicalRoot")
	}

	// 9. ui_only package must be rejected by VerifyAPIWorkerFresh.
	uiOnlyRoot := t.TempDir()
	writeVerifiedUIOnlyFixture(t, uiOnlyRoot, "api", "v0.9.6-rc.8", "v0.9.6-rc.8", map[string][]byte{"api.mjs": []byte("export default null")})
	uiOnlyPackages := NewFirstPartyPluginUI(uiOnlyRoot)
	if _, ok := uiOnlyPackages.VerifyAPIWorkerFresh(); ok {
		t.Fatal("ui_only api package must be rejected by VerifyAPIWorkerFresh")
	}
}

func TestAPIWorkerAttestationSinglePassRecheckCatchesDirSwapSymlinkDirAndActiveCtimeTamper(t *testing.T) {
	root := t.TempDir()
	const v1 = "v0.9.6-rc.7"
	writeVerifiedWorkerFixture(t, root, "api", v1, map[string][]byte{"api.mjs": []byte("export default null")})
	packages := NewFirstPartyPluginUI(root)
	att, ok := packages.VerifyAPIWorkerFresh()
	if !ok || !att.RecheckCurrent() {
		t.Fatal("initial VerifyAPIWorkerFresh failed")
	}

	// 1. Same-size + mtime-forged in-place tamper on active.json is caught via ctime.
	activePath := filepath.Join(root, "api", "active.json")
	origActiveInfo, err := os.Lstat(activePath)
	if err != nil {
		t.Fatal(err)
	}
	origActiveBytes, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	forgedActive := append([]byte(nil), origActiveBytes...)
	for i := range forgedActive {
		if forgedActive[i] == 'a' {
			forgedActive[i] = 'b'
			break
		}
	}
	time.Sleep(2 * time.Millisecond)
	if err := os.WriteFile(activePath, forgedActive, origActiveInfo.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(activePath, origActiveInfo.ModTime(), origActiveInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	if att.RecheckCurrent() {
		t.Fatal("same-size + mtime-forged active.json overwrite must fail RecheckCurrent via ctime")
	}
	if _, ok := packages.VerifyAPIWorkerFresh(); ok {
		t.Fatal("forged active.json must fail VerifyAPIWorkerFresh")
	}
	if err := os.WriteFile(activePath, origActiveBytes, origActiveInfo.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	att2, ok := packages.VerifyAPIWorkerFresh()
	if !ok || !att2.RecheckCurrent() {
		t.Fatal("re-attestation after restoring active.json failed")
	}

	// 2. Replacing intermediate ui/ directory with a symlink must fail RecheckCurrent.
	uiDir := filepath.Join(att2.VersionDir(), "ui")
	uiBackup := filepath.Join(t.TempDir(), "ui-backup")
	if err := os.Rename(uiDir, uiBackup); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(uiBackup, uiDir); err != nil {
		t.Fatal(err)
	}
	if att2.RecheckCurrent() {
		t.Fatal("symlinked intermediate ui/ directory must fail RecheckCurrent")
	}
	if _, ok := packages.VerifyAPIWorkerFresh(); ok {
		t.Fatal("symlinked intermediate ui/ directory must fail VerifyAPIWorkerFresh")
	}
	_ = os.Remove(uiDir)
	if err := os.Rename(uiBackup, uiDir); err != nil {
		t.Fatal(err)
	}
	att3, ok := packages.VerifyAPIWorkerFresh()
	if !ok || !att3.RecheckCurrent() {
		t.Fatal("re-attestation after restoring ui/ dir failed")
	}

	// 3. Atomic swap of intermediate ui/ directory with a new real directory (new inode) must fail RecheckCurrent.
	uiAlt := filepath.Join(att3.VersionDir(), "ui-alt")
	if err := os.MkdirAll(uiAlt, 0755); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(uiDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		raw, rerr := os.ReadFile(filepath.Join(uiDir, ent.Name()))
		if rerr != nil {
			t.Fatal(rerr)
		}
		if werr := os.WriteFile(filepath.Join(uiAlt, ent.Name()), raw, 0644); werr != nil {
			t.Fatal(werr)
		}
	}
	uiOld := filepath.Join(t.TempDir(), "ui-old")
	if err := os.Rename(uiDir, uiOld); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(uiAlt, uiDir); err != nil {
		t.Fatal(err)
	}
	if att3.RecheckCurrent() {
		t.Fatal("replaced intermediate ui/ directory (new inode) must fail RecheckCurrent")
	}
}
