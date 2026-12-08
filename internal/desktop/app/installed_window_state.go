//go:build darwin || linux

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"otto/internal/adoption"
	"otto/internal/desktop/popouts"
	"otto/internal/desktop/profilestore"
	"otto/internal/desktop/windowcompat"
	"otto/internal/desktop/windows"
)

// ErrPreCommitWriteFenced signals that window/popout disk writes are deferred
// because a selected adoption generation has not yet reached data_ready or
// committed (so InitialProfile must remain untouched for verifyInitialTargetSnapshot).
var ErrPreCommitWriteFenced = errors.New("window state write deferred before adoption data_ready")

// InstalledWindowStateConfig configures ownership-gated window/popout state
// persistence for an installed or selected Wails run without binding to any
// ambient user profile directory.
type InstalledWindowStateConfig struct {
	DataDir           string
	StateDir          string
	Ownership         windowcompat.OwnershipProof
	MirrorToTauriRoot bool
	WriteFence        func() error
	Hooks             *windowcompat.WriteHooks
	OnSaveError       func(error)
}

// InstalledWindowState wires windowcompat into the real windows.Controller and
// popouts.Service for installed and selected Wails launches. Construction is
// inert and never reads or writes any profile path until invoked.
type InstalledWindowState struct {
	mu              sync.Mutex
	dataDir         string
	stateDir        string
	proof           windowcompat.OwnershipProof
	mirrorToRoot    bool
	writeFence      func() error
	hooks           *windowcompat.WriteHooks
	onSaveError     func(error)
	windowsMeta     windowcompat.LoadMeta
	popoutsMeta     windowcompat.LoadMeta
	lastMirrorErr   *windowcompat.PartialMirrorError
	saveErrs        []error
	deferredWindows *windows.Registry
	deferredPath    string
	deferredWrites  int
}

func NewInstalledWindowState(cfg InstalledWindowStateConfig) *InstalledWindowState {
	return &InstalledWindowState{
		dataDir:      cfg.DataDir,
		stateDir:     cfg.StateDir,
		proof:        cfg.Ownership,
		mirrorToRoot: cfg.MirrorToTauriRoot && cfg.Ownership != nil,
		writeFence:   cfg.WriteFence,
		hooks:        cfg.Hooks,
		onSaveError:  cfg.OnSaveError,
	}
}

// newSelectedOwnedWindowState binds RunSelected's already-held profilestore.Profile
// lock as OwnershipProof without re-acquiring desktop-webkit-profile.lock, and
// fences disk writes until the adoption journal reaches data_ready or committed
// so verifyInitialTargetSnapshot remains intact on pre-commit retries.
func newSelectedOwnedWindowState(prepared *adoption.Prepared, profile *profilestore.Profile, selection adoption.HostSelection, stateDir string, committed bool) *InstalledWindowState {
	if prepared == nil || profile == nil || stateDir == "" {
		return nil
	}
	dataDir := prepared.ProfileDirectory()
	proof, err := windowcompat.NewProfileOwnership(dataDir, stateDir, selection.OwnerUID, profile.Validate)
	if err != nil {
		return nil
	}
	var fence func() error
	if !committed {
		fence = func() error {
			phase, statusErr := prepared.Journal().Status(context.Background(), selection.Generation, selection.EnvelopeSHA256, selection.TypedPlanSHA256)
			if statusErr != nil {
				return statusErr
			}
			if phase == "data_ready" || phase == "committed" {
				return nil
			}
			return ErrPreCommitWriteFenced
		}
	}
	return NewInstalledWindowState(InstalledWindowStateConfig{
		DataDir:           dataDir,
		StateDir:          stateDir,
		Ownership:         proof,
		MirrorToTauriRoot: true,
		WriteFence:        fence,
	})
}

// newInstalledWindowStateFromOptions constructs an inert InstalledWindowState
// from captured InstalledOptions. Root-to-desktop fallback and rollback
// mirroring are enabled ONLY when a verified profile owner (Continuity.Profile)
// is present; otherwise Ownership remains nil and root reads are refused.
func newInstalledWindowStateFromOptions(o InstalledOptions) *InstalledWindowState {
	if o.WindowState != nil {
		return o.WindowState
	}
	if o.WindowStateDataDir == "" || o.StateDir == "" {
		return nil
	}
	var proof windowcompat.OwnershipProof
	if o.Continuity != nil && o.Continuity.Profile != nil {
		p, err := windowcompat.NewProfileOwnership(
			o.WindowStateDataDir,
			o.StateDir,
			uint32(os.Geteuid()),
			o.Continuity.Profile.Validate,
		)
		if err == nil {
			proof = p
		}
	}
	return NewInstalledWindowState(InstalledWindowStateConfig{
		DataDir:           o.WindowStateDataDir,
		StateDir:          o.StateDir,
		Ownership:         proof,
		MirrorToTauriRoot: proof != nil,
		OnSaveError:       o.OnWindowStateError,
	})
}

func (s *InstalledWindowState) DataDir() string {
	if s == nil {
		return ""
	}
	return s.dataDir
}

func (s *InstalledWindowState) StateDir() string {
	if s == nil {
		return ""
	}
	return s.stateDir
}

func (s *InstalledWindowState) HasOwnershipProof() bool {
	if s == nil {
		return false
	}
	return s.proof != nil
}

func (s *InstalledWindowState) WindowsLoadMeta() windowcompat.LoadMeta {
	if s == nil {
		return windowcompat.LoadMeta{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.windowsMeta
}

func (s *InstalledWindowState) PopoutsLoadMeta() windowcompat.LoadMeta {
	if s == nil {
		return windowcompat.LoadMeta{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.popoutsMeta
}

func (s *InstalledWindowState) LastMirrorError() *windowcompat.PartialMirrorError {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastMirrorErr == nil {
		return nil
	}
	cp := *s.lastMirrorErr
	return &cp
}

func (s *InstalledWindowState) SaveErrors() []error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]error(nil), s.saveErrs...)
}

func (s *InstalledWindowState) DeferredWrites() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deferredWrites
}

// FlushDeferredWindows persists the most recent pre-commit deferred window
// registry once WriteFence permits writes (e.g. after data_ready/committed).
func (s *InstalledWindowState) FlushDeferredWindows() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	reg := s.deferredWindows
	path := s.deferredPath
	s.mu.Unlock()
	if reg == nil {
		return nil
	}
	return (&installedWindowsPersistence{owner: s, path: path}).Save(*reg)
}

func (s *InstalledWindowState) SetWriteHooks(hooks *windowcompat.WriteHooks) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.hooks = hooks
	s.mu.Unlock()
}

func (s *InstalledWindowState) writeOptions() windowcompat.WriteOptions {
	s.mu.Lock()
	hooks := s.hooks
	mirror := s.mirrorToRoot
	s.mu.Unlock()
	return windowcompat.WriteOptions{
		Mode:              windowcompat.LockModeOwnedShell,
		MirrorToTauriRoot: mirror,
		Hooks:             hooks,
	}
}

func (s *InstalledWindowState) recordSaveOutcome(err error) {
	s.mu.Lock()
	if err == nil {
		s.lastMirrorErr = nil
		s.mu.Unlock()
		return
	}
	s.saveErrs = append(s.saveErrs, err)
	var pme *windowcompat.PartialMirrorError
	if errors.As(err, &pme) {
		cp := *pme
		s.lastMirrorErr = &cp
	}
	cb := s.onSaveError
	s.mu.Unlock()
	if cb != nil {
		cb(err)
	}
}

// WindowsPersistence returns a windows.Persistence adapter backed by
// windowcompat.LoadWindowsOwned and windowcompat.SaveWindowsOwned.
func (s *InstalledWindowState) WindowsPersistence(desktopPath string) windows.Persistence {
	if s == nil {
		return nil
	}
	if desktopPath == "" && s.stateDir != "" {
		desktopPath = filepath.Join(s.stateDir, windowcompat.WindowsFileName)
	}
	return &installedWindowsPersistence{owner: s, path: desktopPath}
}

// PopoutsPersistence returns a popouts.Persistence adapter backed by
// windowcompat.LoadPopoutsOwned and windowcompat.RecordPopoutCloseOwned.
func (s *InstalledWindowState) PopoutsPersistence(desktopPath string) popouts.Persistence {
	if s == nil {
		return nil
	}
	if desktopPath == "" && s.stateDir != "" {
		desktopPath = filepath.Join(s.stateDir, windowcompat.PopoutsFileName)
	}
	return &installedPopoutsPersistence{owner: s, path: desktopPath}
}

type installedWindowsPersistence struct {
	owner *InstalledWindowState
	path  string
}

func (p *installedWindowsPersistence) Load() windows.Registry {
	reg, meta := windowcompat.LoadWindowsOwned(p.owner.proof, p.path)
	p.owner.mu.Lock()
	p.owner.windowsMeta = meta
	p.owner.mu.Unlock()
	out := windows.Registry{
		NextID:  reg.NextID,
		Windows: make([]windows.Frame, 0, len(reg.Windows)),
	}
	for _, f := range reg.Windows {
		out.Windows = append(out.Windows, windows.Frame{
			Label:      f.Label,
			X:          f.X,
			Y:          f.Y,
			W:          f.W,
			H:          f.H,
			Fullscreen: f.Fullscreen,
		})
	}
	return out
}

func (p *installedWindowsPersistence) Save(reg windows.Registry) error {
	p.owner.mu.Lock()
	fence := p.owner.writeFence
	p.owner.mu.Unlock()
	if fence != nil {
		if fenceErr := fence(); fenceErr != nil {
			if errors.Is(fenceErr, ErrPreCommitWriteFenced) {
				cp := windows.Registry{
					NextID:  reg.NextID,
					Windows: append([]windows.Frame(nil), reg.Windows...),
				}
				p.owner.mu.Lock()
				p.owner.deferredWindows = &cp
				p.owner.deferredPath = p.path
				p.owner.deferredWrites++
				p.owner.mu.Unlock()
				// Return nil so OnNativeReady -> Restore does not abort startup
				// while keeping profile/ byte-identical to InitialProfile.
				return nil
			}
			p.owner.recordSaveOutcome(fenceErr)
			return fenceErr
		}
	}
	p.owner.mu.Lock()
	p.owner.deferredWindows = nil
	p.owner.mu.Unlock()

	compat := windowcompat.WindowsRegistry{
		NextID:  reg.NextID,
		Windows: make([]windowcompat.WinFrame, 0, len(reg.Windows)),
	}
	for _, f := range reg.Windows {
		compat.Windows = append(compat.Windows, windowcompat.WinFrame{
			Label:      f.Label,
			X:          f.X,
			Y:          f.Y,
			W:          f.W,
			H:          f.H,
			Fullscreen: f.Fullscreen,
		})
	}
	err := windowcompat.SaveWindowsOwned(p.owner.proof, p.path, compat, p.owner.writeOptions())
	p.owner.recordSaveOutcome(err)
	return err
}

type installedPopoutsPersistence struct {
	owner *InstalledWindowState
	path  string
}

func (p *installedPopoutsPersistence) LoadFrame(route string) (windows.Frame, bool) {
	st, meta := windowcompat.LoadPopoutsOwned(p.owner.proof, p.path)
	p.owner.mu.Lock()
	p.owner.popoutsMeta = meta
	p.owner.mu.Unlock()
	f, ok := st.Frames[route]
	if !ok {
		return windows.Frame{}, false
	}
	return windows.Frame{
		Label:      f.Label,
		X:          f.X,
		Y:          f.Y,
		W:          f.W,
		H:          f.H,
		Fullscreen: f.Fullscreen,
	}, true
}

func (p *installedPopoutsPersistence) Remember(route string, frame windows.Frame) error {
	p.owner.mu.Lock()
	fence := p.owner.writeFence
	p.owner.mu.Unlock()
	if fence != nil {
		if fenceErr := fence(); fenceErr != nil {
			p.owner.recordSaveOutcome(fenceErr)
			return fenceErr
		}
	}
	_, err := windowcompat.RecordPopoutCloseOwned(p.owner.proof, p.path, route, windowcompat.WinFrame{
		Label:      frame.Label,
		X:          frame.X,
		Y:          frame.Y,
		W:          frame.W,
		H:          frame.H,
		Fullscreen: frame.Fullscreen,
	}, p.owner.writeOptions())
	p.owner.recordSaveOutcome(err)
	return err
}
