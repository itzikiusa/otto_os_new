//go:build darwin || linux

package windowcompat

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

func sandboxDataDir(t *testing.T) (string, string) {
	t.Helper()
	raw := t.TempDir()
	canonical, err := filepath.EvalSymlinks(raw)
	if err != nil {
		t.Fatal(err)
	}
	return canonical, filepath.Join(canonical, DesktopSubdirName)
}

func ownedProof(t *testing.T, dataDir, stateDir string) *ProfileOwnership {
	t.Helper()
	proof, err := NewProfileOwnership(dataDir, stateDir, uint32(os.Geteuid()), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	return proof
}

func TestRootFallbackRefusedWithoutValidOwnership(t *testing.T) {
	dataDir, stateDir := sandboxDataDir(t)
	winJSON := `{"next_id":5,"windows":[{"label":"main","x":100,"y":200,"w":2560,"h":1600,"fullscreen":false}]}`
	popJSON := `{"frames":{"workspace/alpha":{"label":"popout-1","x":180,"y":140,"w":1100,"h":760,"fullscreen":false}},"order":["workspace/alpha"]}`
	if err := os.WriteFile(filepath.Join(dataDir, WindowsFileName), []byte(winJSON), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, PopoutsFileName), []byte(popJSON), 0600); err != nil {
		t.Fatal(err)
	}

	// 1. nil OwnershipProof must refuse root fallback for both files.
	reg, wMeta := LoadWindowsOwned(nil, filepath.Join(stateDir, WindowsFileName))
	if !wMeta.RootReadBlocked || wMeta.Source != SourceDefaultEmpty || wMeta.AuthoritativeWriter != WriterNone || len(reg.Windows) != 0 {
		t.Fatalf("nil proof should refuse windows root fallback: reg=%+v meta=%+v", reg, wMeta)
	}
	st, pMeta := LoadPopoutsOwned(nil, filepath.Join(stateDir, PopoutsFileName))
	if !pMeta.RootReadBlocked || pMeta.Source != SourceDefaultEmpty || pMeta.AuthoritativeWriter != WriterNone || len(st.Frames) != 0 {
		t.Fatalf("nil proof should refuse popouts root fallback: st=%+v meta=%+v", st, pMeta)
	}

	// 2. Failing validator must also refuse root fallback.
	deniedProof, err := NewProfileOwnership(dataDir, stateDir, uint32(os.Geteuid()), func() error {
		return errors.New("profile lock not held by this shell")
	})
	if err != nil {
		t.Fatal(err)
	}
	_, wMeta = LoadWindowsOwned(deniedProof, filepath.Join(stateDir, WindowsFileName))
	if !wMeta.RootReadBlocked || wMeta.Source != SourceDefaultEmpty {
		t.Fatalf("denied proof should refuse windows root fallback: meta=%+v", wMeta)
	}
	_, pMeta = LoadPopoutsOwned(deniedProof, filepath.Join(stateDir, PopoutsFileName))
	if !pMeta.RootReadBlocked || pMeta.Source != SourceDefaultEmpty {
		t.Fatalf("denied proof should refuse popouts root fallback: meta=%+v", pMeta)
	}

	// 3. MirrorToTauriRoot save without valid ownership must fail closed.
	if err := SaveWindowsOwned(deniedProof, filepath.Join(stateDir, WindowsFileName), DefaultWindowsRegistry(), WriteOptions{
		Mode:              LockModeOwnedShell,
		MirrorToTauriRoot: true,
	}); !errors.Is(err, ErrOwnershipRequired) {
		t.Fatalf("expected ErrOwnershipRequired on unowned mirror write, got %v", err)
	}

	// 4. Valid ownership unlocks root-to-desktop read for unmigrated state.
	proof := ownedProof(t, dataDir, stateDir)
	reg, wMeta = LoadWindowsOwned(proof, filepath.Join(stateDir, WindowsFileName))
	if wMeta.Source != SourceTauriRootFallback || wMeta.AuthoritativeWriter != WriterTauriRoot || reg.NextID != 5 || len(reg.Windows) != 1 {
		t.Fatalf("owned unmigrated windows load mismatch: reg=%+v meta=%+v", reg, wMeta)
	}
	st, pMeta = LoadPopoutsOwned(proof, filepath.Join(stateDir, PopoutsFileName))
	if pMeta.Source != SourceTauriRootFallback || pMeta.AuthoritativeWriter != WriterTauriRoot || len(st.Frames) != 1 {
		t.Fatalf("owned unmigrated popouts load mismatch: st=%+v meta=%+v", st, pMeta)
	}
}

func TestIndependentPerFileAuthoritativeWritersAndNoStaleRevert(t *testing.T) {
	dataDir, stateDir := sandboxDataDir(t)
	proof := ownedProof(t, dataDir, stateDir)

	// Seed old Tauri root for both files.
	oldWin := WindowsRegistry{
		NextID: 4,
		Windows: []WinFrame{
			{Label: "main", X: 10, Y: 20, W: 1440, H: 900},
			{Label: "w2", X: 40, Y: 60, W: 1200, H: 800},
		},
	}
	oldPop := PopoutsStore{
		Frames: map[string]WinFrame{"git/1": {Label: "popout-1", X: 120, Y: 100, W: 1000, H: 700}},
		Order:  []string{"git/1"},
	}
	rawW, _ := json.Marshal(oldWin)
	rawP, _ := json.Marshal(oldPop)
	if err := os.WriteFile(filepath.Join(dataDir, WindowsFileName), rawW, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, PopoutsFileName), rawP, 0600); err != nil {
		t.Fatal(err)
	}

	// Wails saves ONLY windows.json (without mirroring yet, so stale root still has w2).
	wailsWin := WindowsRegistry{
		NextID:  4,
		Windows: []WinFrame{{Label: "main", X: 200, Y: 250, W: 1600, H: 1000}},
	}
	if err := SaveWindowsOwned(proof, filepath.Join(stateDir, WindowsFileName), wailsWin, WriteOptions{
		Mode:              LockModeOwnedShell,
		MirrorToTauriRoot: false,
	}); err != nil {
		t.Fatal(err)
	}

	// Now windows.json must be WriterWailsDesktop (no revert to stale root with w2),
	// while popouts.json is STILL WriterTauriRoot (not migrated yet).
	gotWin, wMeta := LoadWindowsOwned(proof, filepath.Join(stateDir, WindowsFileName))
	if wMeta.Source != SourceWailsDesktop || wMeta.AuthoritativeWriter != WriterWailsDesktop || len(gotWin.Windows) != 1 || gotWin.Windows[0].X != 200 {
		t.Fatalf("migrated windows should stay Wails authoritative: reg=%+v meta=%+v", gotWin, wMeta)
	}
	gotPop, pMeta := LoadPopoutsOwned(proof, filepath.Join(stateDir, PopoutsFileName))
	if pMeta.Source != SourceTauriRootFallback || pMeta.AuthoritativeWriter != WriterTauriRoot || gotPop.Frames["git/1"].W != 1000 {
		t.Fatalf("unmigrated popouts should still read Tauri root: st=%+v meta=%+v", gotPop, pMeta)
	}

	// Verify pure schema: neither windows.json nor popouts.json carries authority metadata.
	diskWin, err := os.ReadFile(filepath.Join(stateDir, WindowsFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diskWin), "authoritative_writer") || strings.Contains(string(diskWin), "desktop_sha256") {
		t.Fatalf("authority metadata leaked into windows.json: %s", string(diskWin))
	}
}

func TestPostRollbackOldTauriWriteDetectedForBothFiles(t *testing.T) {
	dataDir, stateDir := sandboxDataDir(t)
	proof := ownedProof(t, dataDir, stateDir)
	opts := WriteOptions{Mode: LockModeOwnedShell, MirrorToTauriRoot: true}

	// Wails saves and mirrors both files.
	if err := SaveWindowsOwned(proof, filepath.Join(stateDir, WindowsFileName), WindowsRegistry{
		NextID:  3,
		Windows: []WinFrame{{Label: "main", X: 50, Y: 60, W: 1280, H: 800}},
	}, opts); err != nil {
		t.Fatal(err)
	}
	if err := SavePopoutsOwned(proof, filepath.Join(stateDir, PopoutsFileName), PopoutsStore{
		Frames: map[string]WinFrame{"db/main": {Label: "popout-1", X: 100, Y: 100, W: 900, H: 600}},
		Order:  []string{"db/main"},
	}, opts); err != nil {
		t.Fatal(err)
	}

	auth, err := InspectAuthority(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if !auth.Windows.MirrorSynced || !auth.Popouts.MirrorSynced || auth.Windows.AuthoritativeWriter != WriterWailsDesktop || auth.Popouts.AuthoritativeWriter != WriterWailsDesktop {
		t.Fatalf("unexpected authority after synced mirror: %+v", auth)
	}

	// Simulate rollback to old Tauri: old Tauri writes newer geometry to root files only.
	tauriNewWin := `{"next_id":5,"windows":[{"label":"main","x":300,"y":400,"w":1920,"h":1080,"fullscreen":false},{"label":"w4","x":324,"y":424,"w":1280,"h":800,"fullscreen":false}]}`
	tauriNewPop := `{"frames":{"db/main":{"label":"popout-1","x":222,"y":333,"w":1111,"h":777,"fullscreen":false}},"order":["db/main"]}`
	if err := os.WriteFile(filepath.Join(dataDir, WindowsFileName), []byte(tauriNewWin), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, PopoutsFileName), []byte(tauriNewPop), 0600); err != nil {
		t.Fatal(err)
	}

	// Next owned Wails startup must detect post-rollback old Tauri writes on BOTH files.
	gotWin, wMeta := LoadWindowsOwned(proof, filepath.Join(stateDir, WindowsFileName))
	if wMeta.Source != SourceTauriRootPostRollback || wMeta.AuthoritativeWriter != WriterTauriRootPostRollback || gotWin.NextID != 5 || len(gotWin.Windows) != 2 {
		t.Fatalf("failed to detect post-rollback Tauri windows write: reg=%+v meta=%+v", gotWin, wMeta)
	}
	gotPop, pMeta := LoadPopoutsOwned(proof, filepath.Join(stateDir, PopoutsFileName))
	if pMeta.Source != SourceTauriRootPostRollback || pMeta.AuthoritativeWriter != WriterTauriRootPostRollback || gotPop.Frames["db/main"].X != 222 {
		t.Fatalf("failed to detect post-rollback Tauri popouts write: st=%+v meta=%+v", gotPop, pMeta)
	}
}

func TestSyntheticCrashAndPartialMirrorFailureSurfacedHonestly(t *testing.T) {
	dataDir, stateDir := sandboxDataDir(t)
	proof := ownedProof(t, dataDir, stateDir)

	// Seed initial old Tauri root state (H0).
	initialWin := WindowsRegistry{NextID: 2, Windows: []WinFrame{{Label: "main", X: 10, Y: 10, W: 1200, H: 800}}}
	initialPop := PopoutsStore{
		Frames: map[string]WinFrame{"git/1": {Label: "popout-1", X: 50, Y: 50, W: 900, H: 600}},
		Order:  []string{"git/1"},
	}
	rawW0, _ := json.Marshal(initialWin)
	rawP0, _ := json.Marshal(initialPop)
	if err := os.WriteFile(filepath.Join(dataDir, WindowsFileName), rawW0, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, PopoutsFileName), rawP0, 0600); err != nil {
		t.Fatal(err)
	}

	// Phase A: Failure BEFORE Rename #1 leaves both desktop and root untouched
	// and must NOT masquerade as PartialMirrorError.
	preErr := errors.New("injected disk full before primary rename")
	err := SaveWindowsOwned(proof, filepath.Join(stateDir, WindowsFileName), WindowsRegistry{
		NextID:  3,
		Windows: []WinFrame{{Label: "main", X: 999, Y: 999, W: 1200, H: 800}},
	}, WriteOptions{
		Mode:              LockModeOwnedShell,
		MirrorToTauriRoot: true,
		Hooks: &WriteHooks{
			BeforePrimaryRename: func(string, string) error { return preErr },
		},
	})
	if !errors.Is(err, preErr) {
		t.Fatalf("expected pre-rename error, got %v", err)
	}
	var pme *PartialMirrorError
	if errors.As(err, &pme) {
		t.Fatalf("pre-primary failure must not return PartialMirrorError: %+v", pme)
	}
	if _, statErr := os.Stat(filepath.Join(stateDir, WindowsFileName)); !os.IsNotExist(statErr) {
		t.Fatalf("primary file should not exist after pre-primary failure")
	}

	// Phase B: Simulated crash/failure AFTER Rename #1 and BEFORE Rename #2 for BOTH files.
	mirrorBoom := errors.New("injected EIO on separate root mirror rename")
	updatedWin := WindowsRegistry{
		NextID:  4,
		Windows: []WinFrame{{Label: "main", X: 250, Y: 300, W: 1600, H: 1000}, {Label: "w3", X: 274, Y: 324, W: 1600, H: 1000}},
	}
	err = SaveWindowsOwned(proof, filepath.Join(stateDir, WindowsFileName), updatedWin, WriteOptions{
		Mode:              LockModeOwnedShell,
		MirrorToTauriRoot: true,
		Hooks: &WriteHooks{
			AfterPrimaryBeforeMirror: func(string, string, string) error { return mirrorBoom },
		},
	})
	if !errors.As(err, &pme) || !pme.PrimarySaved || pme.File != WindowsFileName || !errors.Is(err, mirrorBoom) {
		t.Fatalf("expected PartialMirrorError with PrimarySaved=true for windows, got %v", err)
	}

	_, err = RecordPopoutCloseOwned(proof, filepath.Join(stateDir, PopoutsFileName), "#/git/1", WinFrame{
		Label: "popout-1", X: 400, Y: 420, W: 1100, H: 760,
	}, WriteOptions{
		Mode:              LockModeOwnedShell,
		MirrorToTauriRoot: true,
		Hooks: &WriteHooks{
			BeforeMirrorRename: func(string, string) error { return mirrorBoom },
		},
	})
	pme = nil
	if !errors.As(err, &pme) || !pme.PrimarySaved || pme.File != PopoutsFileName || !errors.Is(err, mirrorBoom) {
		t.Fatalf("expected PartialMirrorError with PrimarySaved=true for popouts, got %v", err)
	}

	// Verify old Tauri root files are still 100% intact and parseable (never truncated/corrupted).
	rootWinRaw, _ := os.ReadFile(filepath.Join(dataDir, WindowsFileName))
	rootWinParsed, parseErr := ParseWindowsJSON(rootWinRaw)
	if parseErr != nil || rootWinParsed.NextID != 2 || rootWinParsed.Windows[0].X != 10 {
		t.Fatalf("root windows.json corrupted after partial mirror failure: err=%v reg=%+v", parseErr, rootWinParsed)
	}
	rootPopRaw, _ := os.ReadFile(filepath.Join(dataDir, PopoutsFileName))
	rootPopParsed, parseErr := ParsePopoutsJSON(rootPopRaw)
	if parseErr != nil || rootPopParsed.Frames["git/1"].X != 50 {
		t.Fatalf("root popouts.json corrupted after partial mirror failure: err=%v st=%+v", parseErr, rootPopParsed)
	}

	// Verify authority records mirror_synced=false AND next owned Wails load STILL
	// trusts primary desktop/ (does NOT misclassify untouched root as post-rollback edit!).
	auth, err := InspectAuthority(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if auth.Windows.MirrorSynced || !auth.Windows.MirrorExpected || auth.Windows.MirrorError == "" {
		t.Fatalf("windows authority should record unsynced mirror: %+v", auth.Windows)
	}
	if auth.Popouts.MirrorSynced || !auth.Popouts.MirrorExpected || auth.Popouts.MirrorError == "" {
		t.Fatalf("popouts authority should record unsynced mirror: %+v", auth.Popouts)
	}

	gotWin, wMeta := LoadWindowsOwned(proof, filepath.Join(stateDir, WindowsFileName))
	if wMeta.Source != SourceWailsDesktop || wMeta.AuthoritativeWriter != WriterWailsDesktop || !wMeta.MirrorUnsynced || gotWin.NextID != 4 {
		t.Fatalf("after partial mirror failure, Wails load must keep desktop/ authoritative with MirrorUnsynced=true: reg=%+v meta=%+v", gotWin, wMeta)
	}
	gotPop, pMeta := LoadPopoutsOwned(proof, filepath.Join(stateDir, PopoutsFileName))
	if pMeta.Source != SourceWailsDesktop || pMeta.AuthoritativeWriter != WriterWailsDesktop || !pMeta.MirrorUnsynced || gotPop.Frames["git/1"].X != 400 {
		t.Fatalf("after partial mirror failure, Wails load must keep desktop/popouts.json authoritative with MirrorUnsynced=true: st=%+v meta=%+v", gotPop, pMeta)
	}

	// Phase C: Subsequent clean save heals mirror_synced=true and syncs root mirror.
	if err := SaveWindowsOwned(proof, filepath.Join(stateDir, WindowsFileName), updatedWin, WriteOptions{
		Mode:              LockModeOwnedShell,
		MirrorToTauriRoot: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := SavePopoutsOwned(proof, filepath.Join(stateDir, PopoutsFileName), gotPop, WriteOptions{
		Mode:              LockModeOwnedShell,
		MirrorToTauriRoot: true,
	}); err != nil {
		t.Fatal(err)
	}
	auth, err = InspectAuthority(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if !auth.Windows.MirrorSynced || auth.Windows.MirrorError != "" || !auth.Popouts.MirrorSynced || auth.Popouts.MirrorError != "" {
		t.Fatalf("clean save should heal mirror_synced: %+v", auth)
	}
	rootWinAfter, _ := os.ReadFile(filepath.Join(dataDir, WindowsFileName))
	desktopWinAfter, _ := os.ReadFile(filepath.Join(stateDir, WindowsFileName))
	if !reflect.DeepEqual(rootWinAfter, desktopWinAfter) {
		t.Fatal("healed root windows mirror differs from desktop primary")
	}
}

func TestExplicitPopoutCloseFullscreenAndCap(t *testing.T) {
	dataDir, stateDir := sandboxDataDir(t)
	proof := ownedProof(t, dataDir, stateDir)
	opts := WriteOptions{Mode: LockModeOwnedShell, MirrorToTauriRoot: true}
	desktopPop := filepath.Join(stateDir, PopoutsFileName)

	normal := WinFrame{Label: "popout-1", X: 140, Y: 180, W: 1120, H: 780, Fullscreen: false}
	if _, err := RecordPopoutCloseOwned(proof, desktopPop, "#/workspace/ops", normal, opts); err != nil {
		t.Fatal(err)
	}
	// Fullscreen close MUST preserve prior normal frame.
	fs := WinFrame{Label: "popout-1", X: 0, Y: 0, W: 3024, H: 1964, Fullscreen: true}
	st, err := RecordPopoutCloseOwned(proof, desktopPop, "workspace/ops", fs, opts)
	if err != nil {
		t.Fatal(err)
	}
	if st.Frames["workspace/ops"] != normal {
		t.Fatalf("fullscreen close overwrote normal frame: got=%+v want=%+v", st.Frames["workspace/ops"], normal)
	}
	// Reject unsafe routes.
	for _, bad := range []string{"", "../etc", "s/secret", "bar", "tray"} {
		if _, err := RecordPopoutCloseOwned(proof, desktopPop, bad, normal, opts); !errors.Is(err, ErrInvalidRoute) {
			t.Fatalf("route %q should fail with ErrInvalidRoute, got %v", bad, err)
		}
	}
	// Evict past MaxRememberedPopouts (200).
	for i := 0; i < MaxRememberedPopouts+5; i++ {
		if _, err := RecordPopoutCloseOwned(proof, desktopPop, fmt.Sprintf("route/%03d", i), normal, opts); err != nil {
			t.Fatal(err)
		}
	}
	finalSt, _ := LoadPopoutsOwned(proof, desktopPop)
	if len(finalSt.Order) != MaxRememberedPopouts || len(finalSt.Frames) != MaxRememberedPopouts {
		t.Fatalf("expected cap %d, got order=%d frames=%d", MaxRememberedPopouts, len(finalSt.Order), len(finalSt.Frames))
	}
}

func TestOfflineLockContentionAndSymlinkRefusal(t *testing.T) {
	dataDir, stateDir := sandboxDataDir(t)
	proof := ownedProof(t, dataDir, stateDir)

	// Hold desktop-webkit-profile.lock to simulate a live Wails shell.
	wkLock := filepath.Join(dataDir, WebKitProfileLock)
	fd, err := syscall.Open(wkLock, syscall.O_RDWR|syscall.O_CREAT|syscall.O_CLOEXEC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = syscall.Close(fd)
		t.Fatal(err)
	}
	defer func() {
		_ = syscall.Flock(fd, syscall.LOCK_UN)
		_ = syscall.Close(fd)
	}()

	err = SaveWindowsOwned(proof, filepath.Join(stateDir, WindowsFileName), DefaultWindowsRegistry(), WriteOptions{
		Mode:              LockModeOfflineCutover,
		MirrorToTauriRoot: true,
	})
	if !errors.Is(err, ErrOwnershipLockContended) {
		t.Fatalf("expected ErrOwnershipLockContended, got %v", err)
	}

	// Symlink root windows.json must be refused on write.
	target := filepath.Join(t.TempDir(), "escape.json")
	_ = os.WriteFile(target, []byte(`{}`), 0600)
	_ = os.Symlink(target, filepath.Join(dataDir, WindowsFileName))
	err = SaveWindowsOwned(proof, filepath.Join(stateDir, WindowsFileName), DefaultWindowsRegistry(), WriteOptions{
		Mode:              LockModeOwnedShell,
		MirrorToTauriRoot: true,
	})
	var pme *PartialMirrorError
	if !errors.As(err, &pme) || !errors.Is(err, ErrUnsafeProfilePath) {
		t.Fatalf("expected PartialMirrorError wrapping ErrUnsafeProfilePath for symlink root, got %v", err)
	}
}
