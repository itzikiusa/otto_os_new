//go:build darwin || linux

package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/popouts"
	"otto/internal/desktop/windowcompat"
	"otto/internal/desktop/windows"
)

// fakeDesktopNative implements both windows.Native and popouts.Native in-memory
// so tests exercise the real windows.Controller and popouts.Service lifecycles
// with zero AppKit, browser, launchd, signal, or live-profile dependencies.
type fakeDesktopNative struct {
	mu       sync.Mutex
	live     []windows.Window
	monitors []windows.Monitor
	created  []windows.Frame
	popViews []windows.ViewSpec
	applied  []windows.Frame
	closed   []string
	focused  []string
	quits    int
}

func (n *fakeDesktopNative) Windows(context.Context) ([]windows.Window, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]windows.Window(nil), n.live...), nil
}

func (n *fakeDesktopNative) Monitors(context.Context) ([]windows.Monitor, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]windows.Monitor(nil), n.monitors...), nil
}

func (n *fakeDesktopNative) Create(_ context.Context, f windows.Frame) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.created = append(n.created, f)
	n.live = append(n.live, windows.Window{Frame: f})
	return nil
}

func (n *fakeDesktopNative) Apply(_ context.Context, f windows.Frame) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.applied = append(n.applied, f)
	for i := range n.live {
		if n.live[i].Label == f.Label {
			n.live[i].Frame = f
		}
	}
	return nil
}

func (n *fakeDesktopNative) Close(_ context.Context, label string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.closed = append(n.closed, label)
	for i, w := range n.live {
		if w.Label == label {
			n.live = append(n.live[:i], n.live[i+1:]...)
			break
		}
	}
	return nil
}

func (n *fakeDesktopNative) Quit(context.Context) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.quits++
	return nil
}

func (n *fakeDesktopNative) CreateView(_ context.Context, spec windows.ViewSpec) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.popViews = append(n.popViews, spec)
	if spec.Frame != nil {
		n.live = append(n.live, windows.Window{Frame: *spec.Frame})
	}
	return nil
}

func (n *fakeDesktopNative) Focus(_ context.Context, label string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.focused = append(n.focused, label)
	return nil
}

func (n *fakeDesktopNative) Hide(context.Context, string) error              { return nil }
func (n *fakeDesktopNative) SetRoute(context.Context, string, string) error { return nil }

func (n *fakeDesktopNative) setLiveFrame(label string, f windows.Frame, focused bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for i := range n.live {
		if n.live[i].Label == label {
			n.live[i].Frame = f
			n.live[i].Focused = focused
			return
		}
	}
	n.live = append(n.live, windows.Window{Frame: f, Focused: focused})
}

func sandboxInstalledDirs(t *testing.T) (string, string) {
	t.Helper()
	raw := t.TempDir()
	canonical, err := filepath.EvalSymlinks(raw)
	if err != nil {
		t.Fatal(err)
	}
	return canonical, filepath.Join(canonical, windowcompat.DesktopSubdirName)
}

func TestInstalledEntryUnownedRefusesRootFallbackWithoutBindingUserProfile(t *testing.T) {
	dataDir, stateDir := sandboxInstalledDirs(t)
	// Place unmigrated legacy Tauri files in the sandbox root.
	if err := os.WriteFile(filepath.Join(dataDir, windowcompat.WindowsFileName),
		[]byte(`{"next_id":7,"windows":[{"label":"main","x":90,"y":80,"w":1400,"h":900,"fullscreen":false}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, windowcompat.PopoutsFileName),
		[]byte(`{"frames":{"workspace/ops":{"label":"popout-1","x":120,"y":130,"w":1000,"h":700,"fullscreen":false}},"order":["workspace/ops"]}`), 0600); err != nil {
		t.Fatal(err)
	}

	host, assets, _, _ := installedFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// RunInstalled with captured WindowStateDataDir and NO Continuity/OwnershipProof
	// must NEVER read legacy root files or bind to an ambient user profile.
	var observed *InstalledWindowState
	shell := &installedNativeShell{run: func(ctx context.Context, boot Boot, _ nativeRunCapabilities) error {
		observed = boot.WindowState
		if observed == nil {
			t.Fatal("expected InstalledWindowState to be wired from InstalledOptions")
		}
		if observed.DataDir() != dataDir || observed.StateDir() != stateDir {
			t.Fatalf("unexpected captured dirs: data=%q state=%q", observed.DataDir(), observed.StateDir())
		}
		if observed.HasOwnershipProof() {
			t.Fatal("unowned installed run must not fabricate an OwnershipProof")
		}
		native := &fakeDesktopNative{
			live:     []windows.Window{{Frame: windows.Frame{Label: "main", X: 10, Y: 10, W: 1280, H: 800}}},
			monitors: []windows.Monitor{{W: 2560, H: 1440}},
		}
		winPath := filepath.Join(boot.StateDir, windowcompat.WindowsFileName)
		ctrl := windows.NewWithPersistence(winPath, observed.WindowsPersistence(winPath), native, nil, nil)
		defer ctrl.Stop()
		if meta := observed.WindowsLoadMeta(); !meta.RootReadBlocked || meta.Source != windowcompat.SourceDefaultEmpty {
			t.Fatalf("unowned windows load should block root read: %+v", meta)
		}
		popPath := filepath.Join(boot.StateDir, windowcompat.PopoutsFileName)
		popSvc := popouts.NewWithPersistence(popPath, observed.PopoutsPersistence(popPath), native, nil)
		defer popSvc.Stop()
		if _, err := popSvc.OpenPopout(ctx, bridge.PopoutArgs{Route: "#/workspace/ops"}); err != nil {
			t.Fatal(err)
		}
		if meta := observed.PopoutsLoadMeta(); !meta.RootReadBlocked || meta.Source != windowcompat.SourceDefaultEmpty {
			t.Fatalf("unowned popouts load should block root read: %+v", meta)
		}
		return nil
	}}

	if err := RunInstalled(context.Background(), InstalledOptions{
		Version:            "fixture",
		Supervisor:         host,
		Shell:              shell,
		Assets:             assets,
		StateDir:           stateDir,
		WindowStateDataDir: dataDir,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestInstalledWindowAndPopoutSourceLifecycleWithOwnershipAndWriterDiscrimination(t *testing.T) {
	ctx := context.Background()
	dataDir, stateDir := sandboxInstalledDirs(t)

	// Seed legacy Tauri root files (old writer).
	legacyWin := `{"next_id":3,"windows":[{"label":"main","x":100,"y":120,"w":1440,"h":900,"fullscreen":false},{"label":"w2","x":140,"y":160,"w":1200,"h":800,"fullscreen":false}]}`
	legacyPop := `{"frames":{"workspace/ops":{"label":"popout-1","x":220,"y":180,"w":1050,"h":720,"fullscreen":false}},"order":["workspace/ops"]}`
	if err := os.WriteFile(filepath.Join(dataDir, windowcompat.WindowsFileName), []byte(legacyWin), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, windowcompat.PopoutsFileName), []byte(legacyPop), 0600); err != nil {
		t.Fatal(err)
	}

	proof, err := windowcompat.NewProfileOwnership(dataDir, stateDir, uint32(os.Geteuid()), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	ws := NewInstalledWindowState(InstalledWindowStateConfig{
		DataDir:           dataDir,
		StateDir:          stateDir,
		Ownership:         proof,
		MirrorToTauriRoot: true,
	})

	native := &fakeDesktopNative{
		live: []windows.Window{
			{Frame: windows.Frame{Label: "main", X: 0, Y: 0, W: 1280, H: 800}, Focused: true},
			{Frame: windows.Frame{Label: "otto-bar", X: 0, Y: 0, W: 600, H: 80}},
		},
		monitors: []windows.Monitor{{W: 2560, H: 1600}},
	}

	winPath := filepath.Join(stateDir, windowcompat.WindowsFileName)
	popPath := filepath.Join(stateDir, windowcompat.PopoutsFileName)

	// 1. Real windows.Controller loads unmigrated Tauri root under valid ownership.
	ctrl := windows.NewWithPersistence(winPath, ws.WindowsPersistence(winPath), native, nil, nil)
	defer ctrl.Stop()
	if meta := ws.WindowsLoadMeta(); meta.Source != windowcompat.SourceTauriRootFallback || meta.AuthoritativeWriter != windowcompat.WriterTauriRoot {
		t.Fatalf("expected Tauri root fallback for unmigrated windows.json: %+v", meta)
	}
	if err := ctrl.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	// Restore applied main + created w2 + saved desktop/windows.json & mirrored root.
	if len(native.applied) != 1 || native.applied[0].X != 100 || len(native.created) != 1 || native.created[0].Label != "w2" {
		t.Fatalf("unexpected Restore native calls: applied=%+v created=%+v", native.applied, native.created)
	}

	// 2. Real popouts.Service opens remembered route: at this point windows.json is
	// ALREADY migrated to Wails while popouts.json is STILL unmigrated Tauri root!
	popSvc := popouts.NewWithPersistence(popPath, ws.PopoutsPersistence(popPath), native, nil)
	defer popSvc.Stop()
	popLabel, err := popSvc.OpenPopout(ctx, bridge.PopoutArgs{Route: "#/workspace/ops"})
	if err != nil || popLabel != "popout-1" {
		t.Fatalf("OpenPopout failed: label=%q err=%v", popLabel, err)
	}
	if meta := ws.PopoutsLoadMeta(); meta.Source != windowcompat.SourceTauriRootFallback || meta.AuthoritativeWriter != windowcompat.WriterTauriRoot {
		t.Fatalf("popouts.json should independently detect unmigrated Tauri root: %+v", meta)
	}
	if len(native.popViews) != 1 || native.popViews[0].Frame.X != 220 || native.popViews[0].Frame.W != 1050 {
		t.Fatalf("popout did not restore remembered physical frame: %+v", native.popViews)
	}
	if _, err := popSvc.OpenPopout(ctx, bridge.PopoutArgs{Route: "s/secret"}); err == nil {
		t.Fatal("unsafe popout route s/secret must be rejected")
	}

	// Close through the native role callback so both persistence and the window registry see the close.
	roles := roleLifecycle{hooks: roleHooks{popoutClose: popSvc.CloseRequested, windowClose: ctrl.CloseRequested}}

	// 3. Move popout-1 and close (normal): saves to desktop/popouts.json + mirrors root.
	native.setLiveFrame(popLabel, windows.Frame{Label: popLabel, X: 310, Y: 290, W: 1120, H: 780, Fullscreen: false}, false)
	if err := roles.closeRequested(ctx, popLabel); err != nil {
		t.Fatal(err)
	}

	// Re-open popout, toggle fullscreen, and close: fullscreen close must NOT overwrite normal frame!
	popLabel2, err := popSvc.OpenPopout(ctx, bridge.PopoutArgs{Route: "workspace/ops"})
	if err != nil {
		t.Fatal(err)
	}
	native.setLiveFrame(popLabel2, windows.Frame{Label: popLabel2, X: 0, Y: 0, W: 2560, H: 1600, Fullscreen: true}, false)
	if err := roles.closeRequested(ctx, popLabel2); err != nil {
		t.Fatal(err)
	}

	// 4. Open new window (w3), close non-last window (w2), then close w3, then close last (main -> PrepareQuit).
	w3, err := ctrl.NewWindow(ctx)
	if err != nil || w3.Label != "w3" {
		t.Fatalf("expected monotonic w3, got frame=%+v err=%v", w3, err)
	}
	if err := ctrl.CloseRequested(ctx, "w2"); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.CloseRequested(ctx, "w3"); err != nil {
		t.Fatal(err)
	}
	// Move main before closing last remaining window: CloseRequested triggers Quit/PrepareQuit snapshot.
	native.setLiveFrame("main", windows.Frame{Label: "main", X: 333, Y: 222, W: 1500, H: 950}, true)
	if err := ctrl.CloseRequested(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if native.quits != 1 {
		t.Fatalf("closing last window should invoke native Quit once, got %d", native.quits)
	}

	// Verify saved desktop and mirrored root files match exact schema and lifecycle rules:
	// - main preserved at (333,222), w2/w3 forgotten, next_id stays monotonic (4),
	// - otto-bar and popout-* excluded from windows.json,
	// - popouts.json preserved normal frame (310,290) despite fullscreen close,
	// - both files marked authoritative_writer=wails_desktop + mirror_synced=true.
	regDesktop, wMeta := windowcompat.LoadWindowsOwned(proof, winPath)
	if wMeta.AuthoritativeWriter != windowcompat.WriterWailsDesktop || regDesktop.NextID != 4 || len(regDesktop.Windows) != 1 || regDesktop.Windows[0].Label != "main" || regDesktop.Windows[0].X != 333 {
		t.Fatalf("unexpected final windows state: reg=%+v meta=%+v", regDesktop, wMeta)
	}
	popDesktop, pMeta := windowcompat.LoadPopoutsOwned(proof, popPath)
	if pMeta.AuthoritativeWriter != windowcompat.WriterWailsDesktop || popDesktop.Frames["workspace/ops"].X != 310 || popDesktop.Frames["workspace/ops"].Fullscreen {
		t.Fatalf("unexpected final popouts state: st=%+v meta=%+v", popDesktop, pMeta)
	}
	// Exact byte parity with rollback root mirrors.
	for _, name := range []string{windowcompat.WindowsFileName, windowcompat.PopoutsFileName} {
		dBytes, _ := os.ReadFile(filepath.Join(stateDir, name))
		rBytes, _ := os.ReadFile(filepath.Join(dataDir, name))
		if !reflect.DeepEqual(dBytes, rBytes) {
			t.Fatalf("%s desktop and root mirror differ", name)
		}
	}

	// 5. Simulate rollback to old Tauri: old Tauri writes root files -> next Wails
	// restart detects WriterTauriRootPostRollback for BOTH files.
	rollbackWin := `{"next_id":6,"windows":[{"label":"main","x":410,"y":420,"w":1600,"h":1000,"fullscreen":false}]}`
	rollbackPop := `{"frames":{"workspace/ops":{"label":"popout-9","x":510,"y":520,"w":1000,"h":700,"fullscreen":false}},"order":["workspace/ops"]}`
	if err := os.WriteFile(filepath.Join(dataDir, windowcompat.WindowsFileName), []byte(rollbackWin), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, windowcompat.PopoutsFileName), []byte(rollbackPop), 0600); err != nil {
		t.Fatal(err)
	}

	wsRestart := NewInstalledWindowState(InstalledWindowStateConfig{
		DataDir:           dataDir,
		StateDir:          stateDir,
		Ownership:         proof,
		MirrorToTauriRoot: true,
	})
	ctrl2 := windows.NewWithPersistence(winPath, wsRestart.WindowsPersistence(winPath), native, nil, nil)
	defer ctrl2.Stop()
	if meta := wsRestart.WindowsLoadMeta(); meta.AuthoritativeWriter != windowcompat.WriterTauriRootPostRollback {
		t.Fatalf("expected post-rollback Tauri windows detection: %+v", meta)
	}
	popSvc2 := popouts.NewWithPersistence(popPath, wsRestart.PopoutsPersistence(popPath), native, nil)
	defer popSvc2.Stop()
	if _, err := popSvc2.OpenPopout(ctx, bridge.PopoutArgs{Route: "workspace/ops"}); err != nil {
		t.Fatal(err)
	}
	if meta := wsRestart.PopoutsLoadMeta(); meta.AuthoritativeWriter != windowcompat.WriterTauriRootPostRollback {
		t.Fatalf("expected post-rollback Tauri popouts detection: %+v", meta)
	}
}

func TestInstalledWindowAndPopoutSyntheticCrashAndPartialMirrorRecovery(t *testing.T) {
	ctx := context.Background()
	dataDir, stateDir := sandboxInstalledDirs(t)
	proof, err := windowcompat.NewProfileOwnership(dataDir, stateDir, uint32(os.Geteuid()), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}

	var observedErrors []error
	ws := NewInstalledWindowState(InstalledWindowStateConfig{
		DataDir:           dataDir,
		StateDir:          stateDir,
		Ownership:         proof,
		MirrorToTauriRoot: true,
		OnSaveError:       func(err error) { observedErrors = append(observedErrors, err) },
	})
	native := &fakeDesktopNative{
		live:     []windows.Window{{Frame: windows.Frame{Label: "main", X: 50, Y: 60, W: 1280, H: 800}, Focused: true}},
		monitors: []windows.Monitor{{W: 2560, H: 1600}},
	}
	winPath := filepath.Join(stateDir, windowcompat.WindowsFileName)
	popPath := filepath.Join(stateDir, windowcompat.PopoutsFileName)

	ctrl := windows.NewWithPersistence(winPath, ws.WindowsPersistence(winPath), native, nil, nil)
	defer ctrl.Stop()
	popSvc := popouts.NewWithPersistence(popPath, ws.PopoutsPersistence(popPath), native, nil)
	defer popSvc.Stop()

	// Baseline clean Restore + Popout close (both desktop & root synced at v1).
	if err := ctrl.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	pop1, err := popSvc.OpenPopout(ctx, bridge.PopoutArgs{Route: "git/1"})
	if err != nil {
		t.Fatal(err)
	}
	native.setLiveFrame(pop1, windows.Frame{Label: pop1, X: 100, Y: 100, W: 1000, H: 700}, false)
	popSvc.CloseRequested(ctx, pop1)

	// 1. Pre-primary failure on NewWindow: returns underlying error (NOT PartialMirrorError)
	// and preserves both v1 files untouched.
	preFail := errors.New("synthetic ENOSPC before Rename #1")
	ws.SetWriteHooks(&windowcompat.WriteHooks{
		BeforePrimaryRename: func(string, string) error { return preFail },
	})
	_, err = ctrl.NewWindow(ctx)
	if !errors.Is(err, preFail) {
		t.Fatalf("expected pre-primary error from NewWindow, got %v", err)
	}
	var pme *windowcompat.PartialMirrorError
	if errors.As(err, &pme) {
		t.Fatalf("pre-primary error must not be PartialMirrorError: %+v", pme)
	}

	// 2. Synthetic crash AFTER Rename #1 and BEFORE Rename #2 on windows.Controller.NewWindow:
	// surfaces *PartialMirrorError{PrimarySaved: true}, saves desktop/windows.json,
	// leaves root windows.json at intact v1.
	crashErr := errors.New("synthetic process crash between Rename #1 and Rename #2")
	ws.SetWriteHooks(&windowcompat.WriteHooks{
		AfterPrimaryBeforeMirror: func(string, string, string) error { return crashErr },
	})
	wFrame, err := ctrl.NewWindow(ctx)
	if !errors.As(err, &pme) || !pme.PrimarySaved || pme.File != windowcompat.WindowsFileName || !errors.Is(err, crashErr) {
		t.Fatalf("expected PartialMirrorError from NewWindow, got frame=%+v err=%v", wFrame, err)
	}
	if last := ws.LastMirrorError(); last == nil || !last.PrimarySaved || last.File != windowcompat.WindowsFileName {
		t.Fatalf("InstalledWindowState did not surface LastMirrorError: %+v", last)
	}

	// 3. Synthetic mirror rename failure on popouts.Service.CloseRequested:
	// surfaces *PartialMirrorError{PrimarySaved: true} to OnSaveError & LastMirrorError.
	pop2, err := popSvc.OpenPopout(ctx, bridge.PopoutArgs{Route: "git/1"})
	if err != nil {
		t.Fatal(err)
	}
	native.setLiveFrame(pop2, windows.Frame{Label: pop2, X: 444, Y: 555, W: 1080, H: 740}, false)
	ws.SetWriteHooks(&windowcompat.WriteHooks{
		BeforeMirrorRename: func(string, string) error { return crashErr },
	})
	popSvc.CloseRequested(ctx, pop2)
	if last := ws.LastMirrorError(); last == nil || !last.PrimarySaved || last.File != windowcompat.PopoutsFileName {
		t.Fatalf("popout partial mirror failure was not surfaced: %+v", last)
	}
	if len(observedErrors) < 3 {
		t.Fatalf("expected OnSaveError callback for pre-primary + both partial mirror failures, got %d", len(observedErrors))
	}

	// Verify old Tauri root files are still intact valid JSON at v1 (not corrupted),
	// while desktop files hold the newly saved v2 state.
	rootWinRaw, _ := os.ReadFile(filepath.Join(dataDir, windowcompat.WindowsFileName))
	var rootWinCheck windowcompat.WindowsRegistry
	if err := json.Unmarshal(rootWinRaw, &rootWinCheck); err != nil || len(rootWinCheck.Windows) != 1 {
		t.Fatalf("root windows.json should remain valid v1: err=%v reg=%+v", err, rootWinCheck)
	}
	rootPopRaw, _ := os.ReadFile(filepath.Join(dataDir, windowcompat.PopoutsFileName))
	var rootPopCheck windowcompat.PopoutsStore
	if err := json.Unmarshal(rootPopRaw, &rootPopCheck); err != nil || rootPopCheck.Frames["git/1"].X != 100 {
		t.Fatalf("root popouts.json should remain valid v1: err=%v st=%+v", err, rootPopCheck)
	}

	// 4. Restarting Wails while mirror_synced=false MUST keep desktop/ v2 authoritative
	// with MirrorUnsynced=true, and a subsequent clean save heals mirror_synced=true.
	wsAfterCrash := NewInstalledWindowState(InstalledWindowStateConfig{
		DataDir:           dataDir,
		StateDir:          stateDir,
		Ownership:         proof,
		MirrorToTauriRoot: true,
	})
	ctrlAfter := windows.NewWithPersistence(winPath, wsAfterCrash.WindowsPersistence(winPath), native, nil, nil)
	defer ctrlAfter.Stop()
	if meta := wsAfterCrash.WindowsLoadMeta(); meta.Source != windowcompat.SourceWailsDesktop || meta.AuthoritativeWriter != windowcompat.WriterWailsDesktop || !meta.MirrorUnsynced {
		t.Fatalf("post-crash restart should trust desktop/windows.json with MirrorUnsynced=true: %+v", meta)
	}
	popAfter := popouts.NewWithPersistence(popPath, wsAfterCrash.PopoutsPersistence(popPath), native, nil)
	defer popAfter.Stop()
	pop3, err := popAfter.OpenPopout(ctx, bridge.PopoutArgs{Route: "git/1"})
	if err != nil {
		t.Fatal(err)
	}
	if meta := wsAfterCrash.PopoutsLoadMeta(); meta.Source != windowcompat.SourceWailsDesktop || meta.AuthoritativeWriter != windowcompat.WriterWailsDesktop || !meta.MirrorUnsynced {
		t.Fatalf("post-crash restart should trust desktop/popouts.json with MirrorUnsynced=true: %+v", meta)
	}
	// Clean snapshot + clean popout close heals both mirrors.
	if err := ctrlAfter.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	native.setLiveFrame(pop3, windows.Frame{Label: pop3, X: 444, Y: 555, W: 1080, H: 740}, false)
	popAfter.CloseRequested(ctx, pop3)
	auth, err := windowcompat.InspectAuthority(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if !auth.Windows.MirrorSynced || !auth.Popouts.MirrorSynced || auth.Windows.MirrorError != "" || auth.Popouts.MirrorError != "" {
		t.Fatalf("expected healed authority after clean save, got %+v", auth)
	}
}

func TestSelectedOwnedPreCommitWriteFenceProtectsInitialProfileAndFlushesPostCommit(t *testing.T) {
	ctx := context.Background()
	dataDir, stateDir := sandboxInstalledDirs(t)
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	// Stage exact copied InitialProfile contents (as adoption.Prepare does).
	initialWin := `{"next_id":2,"windows":[{"label":"main","x":80,"y":90,"w":1440,"h":900,"fullscreen":false}]}`
	winPath := filepath.Join(stateDir, windowcompat.WindowsFileName)
	if err := os.WriteFile(winPath, []byte(initialWin), 0600); err != nil {
		t.Fatal(err)
	}

	proof, err := windowcompat.NewProfileOwnership(dataDir, stateDir, uint32(os.Geteuid()), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	committed := false
	ws := NewInstalledWindowState(InstalledWindowStateConfig{
		DataDir:           dataDir,
		StateDir:          stateDir,
		Ownership:         proof,
		MirrorToTauriRoot: true,
		WriteFence: func() error {
			if !committed {
				return ErrPreCommitWriteFenced
			}
			return nil
		},
	})
	native := &fakeDesktopNative{
		live:     []windows.Window{{Frame: windows.Frame{Label: "main", X: 0, Y: 0, W: 1280, H: 800}, Focused: true}},
		monitors: []windows.Monitor{{W: 2560, H: 1600}},
	}
	ctrl := windows.NewWithPersistence(winPath, ws.WindowsPersistence(winPath), native, nil, nil)
	defer ctrl.Stop()

	// Pre-data_ready Restore must succeed (so OnNativeReady does not abort startup)
	// while leaving profile/ 100% untouched for verifyInitialTargetSnapshot.
	if err := ctrl.Restore(ctx); err != nil {
		t.Fatalf("pre-commit fenced Restore should not abort startup: %v", err)
	}
	if ws.DeferredWrites() != 1 {
		t.Fatalf("expected 1 deferred pre-commit write, got %d", ws.DeferredWrites())
	}
	for _, forbidden := range []string{
		filepath.Join(stateDir, windowcompat.WindowStateLockName),
		filepath.Join(stateDir, windowcompat.AuthorityFileName),
		filepath.Join(dataDir, windowcompat.WindowsFileName),
	} {
		if _, statErr := os.Lstat(forbidden); !os.IsNotExist(statErr) {
			t.Fatalf("pre-commit fenced Restore created %s (would break verifyInitialTargetSnapshot)", forbidden)
		}
	}
	gotDisk, _ := os.ReadFile(winPath)
	if string(gotDisk) != initialWin {
		t.Fatalf("pre-commit fenced Restore mutated desktop/windows.json")
	}

	// Once journal reaches data_ready/committed, FlushDeferredWindows commits Rename #1 + Rename #2.
	committed = true
	if err := ws.FlushDeferredWindows(); err != nil {
		t.Fatalf("FlushDeferredWindows failed after commit: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, windowcompat.WindowsFileName)); statErr != nil {
		t.Fatalf("expected rollback root mirror after post-commit flush: %v", statErr)
	}
	auth, err := windowcompat.InspectAuthority(dataDir)
	if err != nil || !auth.Windows.MirrorSynced || auth.Windows.AuthoritativeWriter != windowcompat.WriterWailsDesktop {
		t.Fatalf("unexpected authority after post-commit flush: auth=%+v err=%v", auth, err)
	}
}

func TestPartialMirrorDuringRestoreAllowsReadyAndHeals(t *testing.T) {
	ctx := context.Background()
	dataDir, stateDir := sandboxInstalledDirs(t)
	// Existing old Tauri root file (v1).
	v1 := `{"next_id":2,"windows":[{"label":"main","x":40,"y":50,"w":1280,"h":800,"fullscreen":false}]}`
	if err := os.WriteFile(filepath.Join(dataDir, windowcompat.WindowsFileName), []byte(v1), 0600); err != nil {
		t.Fatal(err)
	}
	proof, err := windowcompat.NewProfileOwnership(dataDir, stateDir, uint32(os.Geteuid()), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	mirrorErr := errors.New("injected read-only root mirror during Restore")
	ws := NewInstalledWindowState(InstalledWindowStateConfig{
		DataDir:           dataDir,
		StateDir:          stateDir,
		Ownership:         proof,
		MirrorToTauriRoot: true,
		Hooks: &windowcompat.WriteHooks{
			BeforeMirrorRename: func(string, string) error { return mirrorErr },
		},
	})
	native := &fakeDesktopNative{
		live:     []windows.Window{{Frame: windows.Frame{Label: "main", X: 40, Y: 50, W: 1280, H: 800}, Focused: true}},
		monitors: []windows.Monitor{{W: 2560, H: 1600}},
	}
	winPath := filepath.Join(stateDir, windowcompat.WindowsFileName)
	ctrl := windows.NewWithPersistence(winPath, ws.WindowsPersistence(winPath), native, nil, nil)
	defer ctrl.Stop()

	// Restore returns *PartialMirrorError{PrimarySaved: true}, which bindPrimary
	// logs and treats as non-fatal for native readiness while keeping the error surfaced.
	restoreErr := ctrl.Restore(ctx)
	var partial *windowcompat.PartialMirrorError
	if !errors.As(restoreErr, &partial) || !partial.PrimarySaved {
		t.Fatalf("expected PartialMirrorError with PrimarySaved=true, got %v", restoreErr)
	}
	if last := ws.LastMirrorError(); last == nil || !last.PrimarySaved {
		t.Fatalf("LastMirrorError not populated: %+v", last)
	}
	// Root file stayed intact old-Tauri-readable JSON.
	rootBytes, _ := os.ReadFile(filepath.Join(dataDir, windowcompat.WindowsFileName))
	if string(rootBytes) != v1 {
		t.Fatalf("root mirror corrupted during partial failure: %s", string(rootBytes))
	}
	// Clean snapshot heals mirror_synced=true.
	ws.SetWriteHooks(nil)
	if err := ctrl.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	auth, err := windowcompat.InspectAuthority(dataDir)
	if err != nil || !auth.Windows.MirrorSynced || auth.Windows.MirrorError != "" {
		t.Fatalf("expected healed authority after Snapshot, got auth=%+v err=%v", auth, err)
	}
}
