//go:build darwin || linux

// Package windowcompat implements ownership-gated, backwards-compatible loading,
// writer provenance tracking, and honest two-step rollback mirroring for Otto's
// persisted `windows.json` and `popouts.json` across Tauri root (`<DataDir>/`)
// and Wails desktop (`<DataDir>/desktop/`).
//
// Two-rename honesty contract:
//   - Saving `<DataDir>/desktop/<file>` (Rename #1) and mirroring to
//     `<DataDir>/<file>` (Rename #2) are TWO SEPARATE per-file atomic renames,
//     NEVER a single cross-directory atomic transaction.
//   - If Rename #1 succeeds and Rename #2 fails or is interrupted, the primary
//     Wails file is durably saved, the old Tauri root file remains uncorrupted,
//     `.window-state-authority.json` records `mirror_synced: false`, and callers
//     receive a typed `*PartialMirrorError` with `PrimarySaved: true`.
//
// Scope boundaries:
//   - Preserves exact physical-pixel JSON schemas shared with Tauri
//     (apps/desktop/src-tauri/src/{windows,popout}.rs) and Wails
//     (internal/desktop/{windows/registry.go,popouts/store.go}).
//   - Never injects metadata keys into `windows.json` or `popouts.json`;
//     per-file authoritative writer provenance lives in private 0600
//     `<DataDir>/desktop/.window-state-authority.json`.
//   - Uses actual local ownership checks and locks without touching
//     internal/adoption/*, SQLite migrations, launchd, credentials, or accounts.
package windowcompat

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	WindowsFileName        = "windows.json"
	PopoutsFileName        = "popouts.json"
	DesktopSubdirName      = "desktop"
	WindowStateLockName    = ".window-state.lock"
	AuthorityFileName      = ".window-state-authority.json"
	WebKitProfileLock      = "desktop-webkit-profile.lock"
	AuthoritySchemaVersion = 1
	MaxRememberedPopouts   = 200
	MaxStateFileBytes      = 4 << 20 // 4 MiB safety ceiling
)

var (
	ErrOwnershipLockContended = errors.New("window state ownership lock is held by another process")
	ErrOwnershipRequired      = errors.New("verified profile ownership is required for root window-state access")
	ErrUnsafeProfilePath      = errors.New("profile or window state path failed ownership/symlink check")
	ErrInvalidRoute           = errors.New("popout route failed safety validation")
)

// PartialMirrorError reports that Rename #1 (primary `<DataDir>/desktop/<file>`)
// committed durably, while the SEPARATE Rename #2 (rollback mirror
// `<DataDir>/<file>`) failed or was interrupted. Callers must treat these as
// two distinct per-file renames, not one atomic cross-directory operation.
type PartialMirrorError struct {
	File         string
	PrimaryPath  string
	MirrorPath   string
	PrimarySaved bool
	Err          error
}

func (e *PartialMirrorError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("windowcompat: primary %s saved at %s, but separate rollback mirror rename to %s failed: %v", e.File, e.PrimaryPath, e.MirrorPath, e.Err)
}

func (e *PartialMirrorError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// WinFrame matches Rust WinFrame (windows.rs:28-36) and Go windows.Frame
// (windows/registry.go:15-22) in physical pixels.
type WinFrame struct {
	Label      string `json:"label"`
	X          int32  `json:"x"`
	Y          int32  `json:"y"`
	W          uint32 `json:"w"`
	H          uint32 `json:"h"`
	Fullscreen bool   `json:"fullscreen"`
}

// WindowsRegistry matches Rust Registry (windows.rs:39-44) and Go windows.Registry.
// Label keys (`main`, `w2`, `w3`, ...) bind `window.__OTTO_WIN__` per-window
// workspace/route state; NextID is strictly monotonic and never reused.
type WindowsRegistry struct {
	NextID  uint32     `json:"next_id"`
	Windows []WinFrame `json:"windows"`
}

// PopoutsStore matches Rust Store (popout.rs:103-110) and Go popouts.store.
// Frames maps normalized selected workspace/view routes -> physical WinFrame.
// Order holds recency (most recent last), capped at MaxRememberedPopouts (200).
type PopoutsStore struct {
	Frames map[string]WinFrame `json:"frames"`
	Order  []string            `json:"order"`
}

// StateSource reports which location satisfied a load.
type StateSource string

const (
	SourceWailsDesktop          StateSource = "wails_desktop_subdir"
	SourceTauriRootFallback     StateSource = "tauri_root_fallback"
	SourceTauriRootPostRollback StateSource = "tauri_root_post_rollback"
	SourceDefaultEmpty          StateSource = "default_empty"
)

// AuthoritativeWriter distinguishes whether old Tauri (`<DataDir>/<file>`) or
// new Wails (`<DataDir>/desktop/<file>`) is authoritative for a given state file.
type AuthoritativeWriter string

const (
	WriterNone                  AuthoritativeWriter = "none"
	WriterTauriRoot             AuthoritativeWriter = "tauri_root"
	WriterWailsDesktop          AuthoritativeWriter = "wails_desktop"
	WriterTauriRootPostRollback AuthoritativeWriter = "tauri_root_post_rollback"
)

// FileAuthority records per-file writer provenance and two-rename mirror state
// in private 0600 `<DataDir>/desktop/.window-state-authority.json`.
type FileAuthority struct {
	AuthoritativeWriter AuthoritativeWriter `json:"authoritative_writer"`
	MigratedFromRoot    bool                `json:"migrated_from_root"`
	DesktopSHA256       string              `json:"desktop_sha256,omitempty"`
	RootMirrorSHA256    string              `json:"root_mirror_sha256,omitempty"`
	MirrorExpected      bool                `json:"mirror_expected"`
	MirrorSynced        bool                `json:"mirror_synced"`
	MirrorError         string              `json:"mirror_error,omitempty"`
}

// AuthorityState tracks authoritative old/new writers independently for both
// `windows.json` and `popouts.json` without mutating either JSON schema.
type AuthorityState struct {
	SchemaVersion uint32        `json:"schema_version"`
	Windows       FileAuthority `json:"windows"`
	Popouts       FileAuthority `json:"popouts"`
}

type LoadMeta struct {
	Source              StateSource
	AuthoritativeWriter AuthoritativeWriter
	Path                string
	RootReadBlocked     bool
	MirrorUnsynced      bool
	MirrorError         string
	Degraded            bool
	Reason              string
}

// OwnershipProof proves that the active caller owns the target profile before
// root-to-desktop migration reads or rollback mirror writes are permitted.
type OwnershipProof interface {
	ValidateOwnership() error
	ProfileDataDir() string
	StateDir() string
	OwnerUID() uint32
}

// ProfileOwnership binds a captured profile DataDir + StateDir to a caller-supplied
// ownership validator (for example `ContinuityBoot.Profile.Validate`). Construction
// never reads live user profiles or touches ambient HOME paths.
type ProfileOwnership struct {
	dataDir  string
	stateDir string
	uid      uint32
	validate func() error
}

func NewProfileOwnership(dataDir, stateDir string, uid uint32, validate func() error) (*ProfileOwnership, error) {
	if !filepath.IsAbs(dataDir) || !filepath.IsAbs(stateDir) {
		return nil, fmt.Errorf("%w: dataDir and stateDir must be absolute", ErrUnsafeProfilePath)
	}
	if validate == nil {
		return nil, fmt.Errorf("%w: ownership validator callback is required", ErrOwnershipRequired)
	}
	return &ProfileOwnership{
		dataDir:  dataDir,
		stateDir: stateDir,
		uid:      uid,
		validate: validate,
	}, nil
}

func (p *ProfileOwnership) ProfileDataDir() string {
	if p == nil {
		return ""
	}
	return p.dataDir
}

func (p *ProfileOwnership) StateDir() string {
	if p == nil {
		return ""
	}
	return p.stateDir
}

func (p *ProfileOwnership) OwnerUID() uint32 {
	if p == nil {
		return 0
	}
	return p.uid
}

func (p *ProfileOwnership) ValidateOwnership() error {
	if p == nil || p.validate == nil {
		return ErrOwnershipRequired
	}
	if err := p.validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrOwnershipRequired, err)
	}
	canonicalData, err := resolveProfileDir(p.dataDir, p.uid)
	if err != nil {
		return err
	}
	wantState := filepath.Join(canonicalData, DesktopSubdirName)
	resolvedState, err := resolveDesktopSubdirPath(p.stateDir, p.uid)
	if err != nil {
		return err
	}
	if resolvedState != wantState {
		return fmt.Errorf("%w: stateDir %q does not belong to owned profile %q", ErrUnsafeProfilePath, resolvedState, wantState)
	}
	return nil
}

// LockMode selects how local ownership locks are enforced on writes.
type LockMode uint8

const (
	// LockModeOwnedShell is used by the running Wails shell that already holds
	// desktop-webkit-profile.lock; serializes writes via desktop/.window-state.lock.
	LockModeOwnedShell LockMode = iota + 1
	// LockModeOfflineCutover verifies desktop-webkit-profile.lock is unlocked
	// (no live Wails shell) AND acquires exclusive desktop/.window-state.lock.
	LockModeOfflineCutover
)

// WriteHooks provides deterministic fault injection for synthetic crash and
// write-failure tests without signals, live processes, or external services.
type WriteHooks struct {
	BeforePrimaryRename      func(file, primaryPath string) error
	AfterPrimaryBeforeMirror func(file, primaryPath, mirrorPath string) error
	BeforeMirrorRename       func(file, mirrorPath string) error
}

type WriteOptions struct {
	Mode              LockMode
	ExpectedUID       *uint32
	MirrorToTauriRoot bool
	Hooks             *WriteHooks
}

// DefaultWindowsRegistry returns the empty rollback-safe default (non-nil slice).
func DefaultWindowsRegistry() WindowsRegistry {
	return WindowsRegistry{NextID: 0, Windows: []WinFrame{}}
}

// DefaultPopoutsStore returns the empty rollback-safe default (non-nil map/slice).
func DefaultPopoutsStore() PopoutsStore {
	return PopoutsStore{Frames: map[string]WinFrame{}, Order: []string{}}
}

// IsRegistryLabel matches windows.rs / windows/registry.go:114-117: excludes
// popouts, browsers, panes, rooms, bar, and tray from windows.json.
func IsRegistryLabel(label string) bool {
	if label == "" || label == "otto-bar" || label == "otto-tray" {
		return false
	}
	for _, prefix := range []string{"popout-", "otto-browser-", "otto-pane-", "room-", "host-room-"} {
		if strings.HasPrefix(label, prefix) {
			return false
		}
	}
	return true
}

// NormalizeRoute matches popout.rs:75-81 (`#/x`, `/x`, `x` -> `x`).
func NormalizeRoute(route string) string {
	s := strings.TrimSpace(route)
	s = strings.TrimLeft(s, "#")
	s = strings.TrimLeft(s, "/")
	return s
}

// RouteOK matches popout.rs:60-72 exact conservative route allowlist.
func RouteOK(route string) bool {
	if route == "" || len(route) > 512 || strings.HasPrefix(route, "/") || strings.Contains(route, "..") {
		return false
	}
	if route == "s" || strings.HasPrefix(route, "s/") {
		return false
	}
	first := route
	if idx := strings.IndexAny(first, "/?"); idx >= 0 {
		first = first[:idx]
	}
	if first == "bar" || first == "tray" {
		return false
	}
	const extra = "/_-.~%:=&?+,@"
	for i := 0; i < len(route); i++ {
		b := route[i]
		isAlphaNum := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
		if !isAlphaNum && strings.IndexByte(extra, b) < 0 {
			return false
		}
	}
	return true
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func resolveProfileDir(dataDir string, uid uint32) (string, error) {
	if !filepath.IsAbs(dataDir) {
		return "", fmt.Errorf("%w: dataDir must be absolute", ErrUnsafeProfilePath)
	}
	canonical, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return "", fmt.Errorf("%w: resolve dataDir: %v", ErrUnsafeProfilePath, err)
	}
	fi, err := os.Lstat(canonical)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return "", fmt.Errorf("%w: dataDir must be a real directory", ErrUnsafeProfilePath)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uid {
		return "", fmt.Errorf("%w: dataDir uid mismatch", ErrUnsafeProfilePath)
	}
	return canonical, nil
}

// resolveDesktopSubdirPath resolves `<DataDir>/desktop` even on first boot when
// `desktop/` has not been created yet, while rejecting symlink leaves.
func resolveDesktopSubdirPath(stateDir string, uid uint32) (string, error) {
	if !filepath.IsAbs(stateDir) {
		return "", fmt.Errorf("%w: stateDir must be absolute", ErrUnsafeProfilePath)
	}
	cleaned := filepath.Clean(stateDir)
	fi, err := os.Lstat(cleaned)
	if err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return "", fmt.Errorf("%w: stateDir must be a real directory", ErrUnsafeProfilePath)
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != uid {
			return "", fmt.Errorf("%w: stateDir uid mismatch", ErrUnsafeProfilePath)
		}
		return filepath.EvalSymlinks(cleaned)
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	parent, err := resolveProfileDir(filepath.Dir(cleaned), uid)
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(cleaned)), nil
}

func readPrivateRegular(path string, uid uint32) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrUnsafeProfilePath, path)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uid {
		return nil, fmt.Errorf("%w: %s uid mismatch", ErrUnsafeProfilePath, path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxStateFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxStateFileBytes {
		return nil, errors.New("window state file exceeds size limit")
	}
	return raw, nil
}

func loadAuthorityFile(desktopDir string, uid uint32) (AuthorityState, bool) {
	path := filepath.Join(desktopDir, AuthorityFileName)
	raw, err := readPrivateRegular(path, uid)
	if err != nil {
		return AuthorityState{SchemaVersion: AuthoritySchemaVersion}, false
	}
	var st AuthorityState
	if err := json.Unmarshal(raw, &st); err != nil || st.SchemaVersion != AuthoritySchemaVersion {
		return AuthorityState{SchemaVersion: AuthoritySchemaVersion}, false
	}
	if st.Windows.AuthoritativeWriter == "" {
		st.Windows.AuthoritativeWriter = WriterNone
	}
	if st.Popouts.AuthoritativeWriter == "" {
		st.Popouts.AuthoritativeWriter = WriterNone
	}
	return st, true
}

func saveAuthorityFile(desktopDir string, st AuthorityState) error {
	st.SchemaVersion = AuthoritySchemaVersion
	if st.Windows.AuthoritativeWriter == "" {
		st.Windows.AuthoritativeWriter = WriterNone
	}
	if st.Popouts.AuthoritativeWriter == "" {
		st.Popouts.AuthoritativeWriter = WriterNone
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return atomicWritePrivate(filepath.Join(desktopDir, AuthorityFileName), raw)
}

// InspectAuthority returns the current persisted per-file authoritative writer
// metadata under `<DataDir>/desktop/.window-state-authority.json` (read-only).
func InspectAuthority(dataDir string) (AuthorityState, error) {
	uid := uint32(os.Geteuid())
	canonical, err := resolveProfileDir(dataDir, uid)
	if err != nil {
		return AuthorityState{}, err
	}
	st, ok := loadAuthorityFile(filepath.Join(canonical, DesktopSubdirName), uid)
	if !ok {
		return AuthorityState{
			SchemaVersion: AuthoritySchemaVersion,
			Windows:       FileAuthority{AuthoritativeWriter: WriterNone},
			Popouts:       FileAuthority{AuthoritativeWriter: WriterNone},
		}, nil
	}
	return st, nil
}

// ParseWindowsJSON parses windows.json with strict Tauri/Wails schema parity:
// rejects null integers, duplicate keys, corrupt JSON, and trailing garbage;
// ignores unknown additive fields for forward compatibility.
func ParseWindowsJSON(raw []byte) (WindowsRegistry, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return DefaultWindowsRegistry(), errors.New("empty windows.json")
	}
	var top map[string]json.RawMessage
	if err := decodeStrictObject(trimmed, &top); err != nil {
		return DefaultWindowsRegistry(), err
	}
	rawNext, okNext := top["next_id"]
	rawWins, okWins := top["windows"]
	if !okNext || !okWins {
		return DefaultWindowsRegistry(), errors.New("windows.json missing required fields")
	}
	nextID, err := parseUint32Strict(rawNext)
	if err != nil {
		return DefaultWindowsRegistry(), fmt.Errorf("windows.json next_id: %w", err)
	}
	var rawFrames []json.RawMessage
	if err := json.Unmarshal(rawWins, &rawFrames); err != nil || rawFrames == nil {
		return DefaultWindowsRegistry(), errors.New("windows.json windows must be an array")
	}
	frames := make([]WinFrame, 0, len(rawFrames))
	for _, rf := range rawFrames {
		frame, err := parseWinFrameStrict(rf)
		if err != nil {
			return DefaultWindowsRegistry(), err
		}
		if IsRegistryLabel(frame.Label) {
			frames = append(frames, frame)
		}
	}
	return WindowsRegistry{NextID: nextID, Windows: frames}, nil
}

// ParsePopoutsJSON parses popouts.json with strict Tauri/Wails schema parity.
func ParsePopoutsJSON(raw []byte) (PopoutsStore, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return DefaultPopoutsStore(), errors.New("empty popouts.json")
	}
	var top map[string]json.RawMessage
	if err := decodeStrictObject(trimmed, &top); err != nil {
		return DefaultPopoutsStore(), err
	}
	out := DefaultPopoutsStore()
	if rawFrames, ok := top["frames"]; ok {
		var frameMap map[string]json.RawMessage
		if err := decodeStrictObject(rawFrames, &frameMap); err != nil {
			return DefaultPopoutsStore(), fmt.Errorf("popouts.json frames: %w", err)
		}
		for route, rf := range frameMap {
			frame, err := parseWinFrameStrict(rf)
			if err != nil {
				return DefaultPopoutsStore(), fmt.Errorf("popouts.json frame %q: %w", route, err)
			}
			out.Frames[route] = frame
		}
	}
	if rawOrder, ok := top["order"]; ok {
		var order []string
		if err := json.Unmarshal(rawOrder, &order); err != nil || order == nil {
			return DefaultPopoutsStore(), errors.New("popouts.json order must be a string array")
		}
		out.Order = order
	}
	return out, nil
}

func decodeStrictObject(raw []byte, dst *map[string]json.RawMessage) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return errors.New("expected JSON object")
	}
	out := make(map[string]json.RawMessage)
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := kTok.(string)
		if !ok {
			return errors.New("object key is not string")
		}
		if _, dup := out[key]; dup {
			return fmt.Errorf("duplicate JSON key %q", key)
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return err
		}
		out[key] = val
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.New("trailing JSON content")
	}
	*dst = out
	return nil
}

func parseInt32Strict(raw json.RawMessage) (int32, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return 0, errors.New("null integer")
	}
	var v int32
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, err
	}
	return v, nil
}

func parseUint32Strict(raw json.RawMessage) (uint32, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return 0, errors.New("null unsigned integer")
	}
	var v uint32
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, err
	}
	return v, nil
}

func parseWinFrameStrict(raw json.RawMessage) (WinFrame, error) {
	var fields map[string]json.RawMessage
	if err := decodeStrictObject(raw, &fields); err != nil {
		return WinFrame{}, err
	}
	var f WinFrame
	rawLabel, ok := fields["label"]
	if !ok || json.Unmarshal(rawLabel, &f.Label) != nil {
		return WinFrame{}, errors.New("WinFrame missing string label")
	}
	var err error
	if f.X, err = parseInt32Strict(fields["x"]); err != nil {
		return WinFrame{}, err
	}
	if f.Y, err = parseInt32Strict(fields["y"]); err != nil {
		return WinFrame{}, err
	}
	if f.W, err = parseUint32Strict(fields["w"]); err != nil {
		return WinFrame{}, err
	}
	if f.H, err = parseUint32Strict(fields["h"]); err != nil {
		return WinFrame{}, err
	}
	if rawFS, ok := fields["fullscreen"]; ok {
		if bytes.Equal(bytes.TrimSpace(rawFS), []byte("null")) {
			return WinFrame{}, errors.New("WinFrame fullscreen cannot be null")
		}
		if err := json.Unmarshal(rawFS, &f.Fullscreen); err != nil {
			return WinFrame{}, err
		}
	}
	return f, nil
}

// LoadWindowsOwned loads `windows.json` enforcing two strict invariants:
//  1. Root-to-desktop fallback (`<DataDir>/windows.json`) occurs ONLY when
//     `proof` is non-nil AND `proof.ValidateOwnership()` succeeds, AND ONLY
//     when `windows.json` is not already migrated to `desktop/` (or old Tauri
//     modified root more recently than Wails' recorded `root_mirror_sha256`).
//  2. Once `desktop/windows.json` is migrated, Wails stays authoritative even
//     if `desktop/windows.json` is intentionally empty or if a prior separate
//     mirror rename failed (`MirrorUnsynced: true`).
func LoadWindowsOwned(proof OwnershipProof, desktopPath string) (WindowsRegistry, LoadMeta) {
	uid := uint32(os.Geteuid())
	if proof != nil {
		uid = proof.OwnerUID()
	}
	desktopDir := filepath.Dir(desktopPath)
	auth, _ := loadAuthorityFile(desktopDir, uid)
	fa := auth.Windows

	primaryRaw, primaryErr := readPrivateRegular(desktopPath, uid)
	alreadyMigrated := fa.MigratedFromRoot || fa.AuthoritativeWriter == WriterWailsDesktop || primaryErr == nil

	var ownershipErr error
	var rootPath string
	if proof == nil {
		ownershipErr = ErrOwnershipRequired
	} else if err := proof.ValidateOwnership(); err != nil {
		ownershipErr = err
	} else {
		canonicalData, err := resolveProfileDir(proof.ProfileDataDir(), uid)
		if err != nil {
			ownershipErr = err
		} else {
			rootPath = filepath.Join(canonicalData, WindowsFileName)
		}
	}

	// Case 1: Not yet migrated -> allow root-to-desktop read ONLY under valid ownership.
	if !alreadyMigrated {
		if ownershipErr != nil {
			return DefaultWindowsRegistry(), LoadMeta{
				Source:              SourceDefaultEmpty,
				AuthoritativeWriter: WriterNone,
				RootReadBlocked:     true,
				Degraded:            true,
				Reason:              ownershipErr.Error(),
			}
		}
		rootRaw, rootErr := readPrivateRegular(rootPath, uid)
		if os.IsNotExist(rootErr) {
			return DefaultWindowsRegistry(), LoadMeta{
				Source:              SourceDefaultEmpty,
				AuthoritativeWriter: WriterNone,
			}
		}
		if rootErr != nil {
			return DefaultWindowsRegistry(), LoadMeta{
				Source:              SourceDefaultEmpty,
				AuthoritativeWriter: WriterNone,
				Degraded:            true,
				Reason:              rootErr.Error(),
			}
		}
		reg, parseErr := ParseWindowsJSON(rootRaw)
		if parseErr != nil {
			return DefaultWindowsRegistry(), LoadMeta{
				Source:              SourceDefaultEmpty,
				AuthoritativeWriter: WriterNone,
				Degraded:            true,
				Reason:              parseErr.Error(),
			}
		}
		return reg, LoadMeta{
			Source:              SourceTauriRootFallback,
			AuthoritativeWriter: WriterTauriRoot,
			Path:                rootPath,
		}
	}

	// Case 2: Already migrated -> detect post-rollback old Tauri write on root
	// ONLY when ownership validates and root hash diverged from Wails' recorded
	// baseline/last mirror hash.
	if ownershipErr == nil && fa.RootMirrorSHA256 != "" {
		if rootRaw, rootErr := readPrivateRegular(rootPath, uid); rootErr == nil {
			if sha256Hex(rootRaw) != fa.RootMirrorSHA256 {
				if reg, parseErr := ParseWindowsJSON(rootRaw); parseErr == nil {
					return reg, LoadMeta{
						Source:              SourceTauriRootPostRollback,
						AuthoritativeWriter: WriterTauriRootPostRollback,
						Path:                rootPath,
					}
				}
			}
		}
	}

	// Case 3: Migrated Wails desktop file remains authoritative; never silently
	// revert to stale pre-migration root.
	unsynced := fa.MirrorExpected && !fa.MirrorSynced
	if primaryErr != nil {
		return DefaultWindowsRegistry(), LoadMeta{
			Source:              SourceDefaultEmpty,
			AuthoritativeWriter: WriterWailsDesktop,
			Path:                desktopPath,
			MirrorUnsynced:      unsynced,
			MirrorError:         fa.MirrorError,
			Degraded:            true,
			Reason:              primaryErr.Error(),
		}
	}
	reg, parseErr := ParseWindowsJSON(primaryRaw)
	if parseErr != nil {
		return DefaultWindowsRegistry(), LoadMeta{
			Source:              SourceDefaultEmpty,
			AuthoritativeWriter: WriterWailsDesktop,
			Path:                desktopPath,
			MirrorUnsynced:      unsynced,
			MirrorError:         fa.MirrorError,
			Degraded:            true,
			Reason:              parseErr.Error(),
		}
	}
	return reg, LoadMeta{
		Source:              SourceWailsDesktop,
		AuthoritativeWriter: WriterWailsDesktop,
		Path:                desktopPath,
		MirrorUnsynced:      unsynced,
		MirrorError:         fa.MirrorError,
	}
}

// LoadPopoutsOwned loads `popouts.json` with the exact same ownership gating,
// migration boundary, and post-rollback old-Tauri writer discrimination as
// LoadWindowsOwned, tracked independently per file.
func LoadPopoutsOwned(proof OwnershipProof, desktopPath string) (PopoutsStore, LoadMeta) {
	uid := uint32(os.Geteuid())
	if proof != nil {
		uid = proof.OwnerUID()
	}
	desktopDir := filepath.Dir(desktopPath)
	auth, _ := loadAuthorityFile(desktopDir, uid)
	fa := auth.Popouts

	primaryRaw, primaryErr := readPrivateRegular(desktopPath, uid)
	alreadyMigrated := fa.MigratedFromRoot || fa.AuthoritativeWriter == WriterWailsDesktop || primaryErr == nil

	var ownershipErr error
	var rootPath string
	if proof == nil {
		ownershipErr = ErrOwnershipRequired
	} else if err := proof.ValidateOwnership(); err != nil {
		ownershipErr = err
	} else {
		canonicalData, err := resolveProfileDir(proof.ProfileDataDir(), uid)
		if err != nil {
			ownershipErr = err
		} else {
			rootPath = filepath.Join(canonicalData, PopoutsFileName)
		}
	}

	if !alreadyMigrated {
		if ownershipErr != nil {
			return DefaultPopoutsStore(), LoadMeta{
				Source:              SourceDefaultEmpty,
				AuthoritativeWriter: WriterNone,
				RootReadBlocked:     true,
				Degraded:            true,
				Reason:              ownershipErr.Error(),
			}
		}
		rootRaw, rootErr := readPrivateRegular(rootPath, uid)
		if os.IsNotExist(rootErr) {
			return DefaultPopoutsStore(), LoadMeta{
				Source:              SourceDefaultEmpty,
				AuthoritativeWriter: WriterNone,
			}
		}
		if rootErr != nil {
			return DefaultPopoutsStore(), LoadMeta{
				Source:              SourceDefaultEmpty,
				AuthoritativeWriter: WriterNone,
				Degraded:            true,
				Reason:              rootErr.Error(),
			}
		}
		st, parseErr := ParsePopoutsJSON(rootRaw)
		if parseErr != nil {
			return DefaultPopoutsStore(), LoadMeta{
				Source:              SourceDefaultEmpty,
				AuthoritativeWriter: WriterNone,
				Degraded:            true,
				Reason:              parseErr.Error(),
			}
		}
		return st, LoadMeta{
			Source:              SourceTauriRootFallback,
			AuthoritativeWriter: WriterTauriRoot,
			Path:                rootPath,
		}
	}

	if ownershipErr == nil && fa.RootMirrorSHA256 != "" {
		if rootRaw, rootErr := readPrivateRegular(rootPath, uid); rootErr == nil {
			if sha256Hex(rootRaw) != fa.RootMirrorSHA256 {
				if st, parseErr := ParsePopoutsJSON(rootRaw); parseErr == nil {
					return st, LoadMeta{
						Source:              SourceTauriRootPostRollback,
						AuthoritativeWriter: WriterTauriRootPostRollback,
						Path:                rootPath,
					}
				}
			}
		}
	}

	unsynced := fa.MirrorExpected && !fa.MirrorSynced
	if primaryErr != nil {
		return DefaultPopoutsStore(), LoadMeta{
			Source:              SourceDefaultEmpty,
			AuthoritativeWriter: WriterWailsDesktop,
			Path:                desktopPath,
			MirrorUnsynced:      unsynced,
			MirrorError:         fa.MirrorError,
			Degraded:            true,
			Reason:              primaryErr.Error(),
		}
	}
	st, parseErr := ParsePopoutsJSON(primaryRaw)
	if parseErr != nil {
		return DefaultPopoutsStore(), LoadMeta{
			Source:              SourceDefaultEmpty,
			AuthoritativeWriter: WriterWailsDesktop,
			Path:                desktopPath,
			MirrorUnsynced:      unsynced,
			MirrorError:         fa.MirrorError,
			Degraded:            true,
			Reason:              parseErr.Error(),
		}
	}
	return st, LoadMeta{
		Source:              SourceWailsDesktop,
		AuthoritativeWriter: WriterWailsDesktop,
		Path:                desktopPath,
		MirrorUnsynced:      unsynced,
		MirrorError:         fa.MirrorError,
	}
}

// LoadWindowsCompat is a convenience wrapper for offline/sandbox callers that
// explicitly validate profile directory ownership by current UID.
func LoadWindowsCompat(dataDir string) (WindowsRegistry, LoadMeta) {
	uid := uint32(os.Geteuid())
	stateDir := filepath.Join(dataDir, DesktopSubdirName)
	proof, err := NewProfileOwnership(dataDir, stateDir, uid, func() error { return nil })
	if err != nil {
		return DefaultWindowsRegistry(), LoadMeta{Source: SourceDefaultEmpty, AuthoritativeWriter: WriterNone, Degraded: true, Reason: err.Error()}
	}
	return LoadWindowsOwned(proof, filepath.Join(stateDir, WindowsFileName))
}

// LoadPopoutsCompat is a convenience wrapper for offline/sandbox callers that
// explicitly validate profile directory ownership by current UID.
func LoadPopoutsCompat(dataDir string) (PopoutsStore, LoadMeta) {
	uid := uint32(os.Geteuid())
	stateDir := filepath.Join(dataDir, DesktopSubdirName)
	proof, err := NewProfileOwnership(dataDir, stateDir, uid, func() error { return nil })
	if err != nil {
		return DefaultPopoutsStore(), LoadMeta{Source: SourceDefaultEmpty, AuthoritativeWriter: WriterNone, Degraded: true, Reason: err.Error()}
	}
	return LoadPopoutsOwned(proof, filepath.Join(stateDir, PopoutsFileName))
}

func withDesktopLock(desktopDir string, mode LockMode, canonicalDataDir string, fn func() error) error {
	// In offline cutover mode, verify desktop-webkit-profile.lock (if present)
	// is NOT held by a live Wails shell before mutating window state.
	if mode == LockModeOfflineCutover && canonicalDataDir != "" {
		wkLock := filepath.Join(canonicalDataDir, WebKitProfileLock)
		if fi, statErr := os.Lstat(wkLock); statErr == nil {
			if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
				return fmt.Errorf("%w: %s is not a regular file", ErrUnsafeProfilePath, wkLock)
			}
			wfd, openErr := syscall.Open(wkLock, syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
			if openErr != nil {
				return openErr
			}
			flockErr := syscall.Flock(wfd, syscall.LOCK_EX|syscall.LOCK_NB)
			if flockErr != nil {
				_ = syscall.Close(wfd)
				if errors.Is(flockErr, syscall.EWOULDBLOCK) || errors.Is(flockErr, syscall.EAGAIN) {
					return ErrOwnershipLockContended
				}
				return flockErr
			}
			defer func() {
				_ = syscall.Flock(wfd, syscall.LOCK_UN)
				_ = syscall.Close(wfd)
			}()
		} else if !os.IsNotExist(statErr) {
			return statErr
		}
	}

	if err := os.MkdirAll(desktopDir, 0700); err != nil {
		return err
	}
	lockPath := filepath.Join(desktopDir, WindowStateLockName)
	fd, err := syscall.Open(lockPath, syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = syscall.Close(fd)
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return ErrOwnershipLockContended
		}
		return err
	}
	defer func() {
		_ = syscall.Flock(fd, syscall.LOCK_UN)
		_ = syscall.Close(fd)
	}()
	return fn()
}

func atomicWritePrivate(path string, raw []byte) error {
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	// Refuse replacing a symlink leaf.
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: refusing to overwrite symlink %s", ErrUnsafeProfilePath, path)
	}
	tmp, err := os.CreateTemp(parent, ".otto-winstate-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	committed = true
	if dir, err := os.Open(parent); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

// writeTwoStepLocked executes two independent per-file atomic renames:
//  1. Primary Wails file (`<StateDir>/<file>`) via atomicWritePrivate.
//  2. Pre-mirror authority checkpoint recording `mirror_synced: false` when
//     mirroring is enabled, preserving the observed root baseline hash so any
//     crash between Rename #1 and Rename #2 is durably distinguishable from a
//     post-rollback old-Tauri write.
//  3. Separate rollback mirror rename (`<DataDir>/<file>`) when enabled. Any
//     failure after Rename #1 returns `*PartialMirrorError{PrimarySaved: true}`.
func writeTwoStepLocked(fileName, primaryPath, rootPath string, raw []byte, uid uint32, opts WriteOptions) error {
	desktopDir := filepath.Dir(primaryPath)
	auth, _ := loadAuthorityFile(desktopDir, uid)
	fa := &auth.Windows
	if fileName == PopoutsFileName {
		fa = &auth.Popouts
	}

	// Capture existing root hash baseline before Rename #1 so if Rename #2 fails
	// on the very first migration save, the untouched root file is NOT later
	// misclassified as a post-rollback Tauri edit.
	baselineRootSHA := fa.RootMirrorSHA256
	if baselineRootSHA == "" && rootPath != "" {
		if rootRaw, err := readPrivateRegular(rootPath, uid); err == nil {
			baselineRootSHA = sha256Hex(rootRaw)
		}
	}

	if opts.Hooks != nil && opts.Hooks.BeforePrimaryRename != nil {
		if err := opts.Hooks.BeforePrimaryRename(fileName, primaryPath); err != nil {
			return err
		}
	}

	// Rename #1: Primary Wails state file.
	if err := atomicWritePrivate(primaryPath, raw); err != nil {
		return err
	}

	newSHA := sha256Hex(raw)
	fa.AuthoritativeWriter = WriterWailsDesktop
	fa.MigratedFromRoot = true
	fa.DesktopSHA256 = newSHA
	fa.RootMirrorSHA256 = baselineRootSHA
	fa.MirrorExpected = opts.MirrorToTauriRoot
	fa.MirrorSynced = !opts.MirrorToTauriRoot
	fa.MirrorError = ""
	// Durably checkpoint pre-mirror state so a crash before Rename #2 is visible.
	_ = saveAuthorityFile(desktopDir, auth)

	if !opts.MirrorToTauriRoot {
		return nil
	}

	failMirror := func(err error) error {
		fa.MirrorExpected = true
		fa.MirrorSynced = false
		fa.MirrorError = err.Error()
		_ = saveAuthorityFile(desktopDir, auth)
		return &PartialMirrorError{
			File:         fileName,
			PrimaryPath:  primaryPath,
			MirrorPath:   rootPath,
			PrimarySaved: true,
			Err:          err,
		}
	}

	if opts.Hooks != nil && opts.Hooks.AfterPrimaryBeforeMirror != nil {
		if err := opts.Hooks.AfterPrimaryBeforeMirror(fileName, primaryPath, rootPath); err != nil {
			return failMirror(err)
		}
	}
	if opts.Hooks != nil && opts.Hooks.BeforeMirrorRename != nil {
		if err := opts.Hooks.BeforeMirrorRename(fileName, rootPath); err != nil {
			return failMirror(err)
		}
	}

	// Rename #2: Separate rollback mirror rename to Tauri root.
	if err := atomicWritePrivate(rootPath, raw); err != nil {
		return failMirror(err)
	}

	fa.RootMirrorSHA256 = newSHA
	fa.MirrorExpected = true
	fa.MirrorSynced = true
	fa.MirrorError = ""
	_ = saveAuthorityFile(desktopDir, auth)
	return nil
}

// SanitizeRegistry filters out non-registry labels (e.g. popout-*), ensures
// Windows is non-nil (never JSON null for old Rust readers), and ensures
// NextID stays strictly greater than any numeric `wN` window label.
func SanitizeRegistry(reg WindowsRegistry) WindowsRegistry {
	clean := make([]WinFrame, 0, len(reg.Windows))
	seen := make(map[string]int, len(reg.Windows))
	nextID := reg.NextID
	for _, f := range reg.Windows {
		if !IsRegistryLabel(f.Label) {
			continue
		}
		if strings.HasPrefix(f.Label, "w") {
			if n, err := strconv.ParseUint(strings.TrimPrefix(f.Label, "w"), 10, 32); err == nil && uint32(n)+1 > nextID {
				nextID = uint32(n) + 1
			}
		}
		if idx, dup := seen[f.Label]; dup {
			clean[idx] = f
		} else {
			seen[f.Label] = len(clean)
			clean = append(clean, f)
		}
	}
	if len(clean) > 0 && nextID < 2 {
		nextID = 2
	}
	return WindowsRegistry{NextID: nextID, Windows: clean}
}

func resolveSavePaths(proof OwnershipProof, desktopPath string, opts WriteOptions) (uid uint32, desktopDir, primaryPath, canonicalData, rootPath string, err error) {
	uid = uint32(os.Geteuid())
	if opts.ExpectedUID != nil {
		uid = *opts.ExpectedUID
	}
	if proof != nil {
		uid = proof.OwnerUID()
		if opts.ExpectedUID != nil {
			uid = *opts.ExpectedUID
		}
	}
	if opts.MirrorToTauriRoot {
		if proof == nil {
			return 0, "", "", "", "", ErrOwnershipRequired
		}
		if err = proof.ValidateOwnership(); err != nil {
			return 0, "", "", "", "", err
		}
		canonicalData, err = resolveProfileDir(proof.ProfileDataDir(), uid)
		if err != nil {
			return 0, "", "", "", "", err
		}
		desktopDir = filepath.Join(canonicalData, DesktopSubdirName)
		fileName := filepath.Base(desktopPath)
		primaryPath = filepath.Join(desktopDir, fileName)
		rootPath = filepath.Join(canonicalData, fileName)
		return uid, desktopDir, primaryPath, canonicalData, rootPath, nil
	}

	desktopDir = filepath.Dir(desktopPath)
	primaryPath = desktopPath
	if proof != nil && proof.ValidateOwnership() == nil {
		if cd, rErr := resolveProfileDir(proof.ProfileDataDir(), uid); rErr == nil {
			canonicalData = cd
			desktopDir = filepath.Join(cd, DesktopSubdirName)
			primaryPath = filepath.Join(desktopDir, filepath.Base(desktopPath))
			rootPath = filepath.Join(cd, filepath.Base(desktopPath))
		}
	}
	return uid, desktopDir, primaryPath, canonicalData, rootPath, nil
}

// SaveWindowsOwned writes old-Tauri-compatible physical-pixel JSON to the Wails
// desktop path (Rename #1), records authoritative writer metadata, and when
// `opts.MirrorToTauriRoot` is true executes a separate rollback mirror rename
// (Rename #2) under verified ownership, surfacing `*PartialMirrorError` if
// Rename #2 fails.
func SaveWindowsOwned(proof OwnershipProof, desktopPath string, reg WindowsRegistry, opts WriteOptions) error {
	clean := SanitizeRegistry(reg)
	raw, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	uid, desktopDir, primaryPath, canonicalData, rootPath, err := resolveSavePaths(proof, desktopPath, opts)
	if err != nil {
		return err
	}
	return withDesktopLock(desktopDir, opts.Mode, canonicalData, func() error {
		return writeTwoStepLocked(WindowsFileName, primaryPath, rootPath, raw, uid, opts)
	})
}

// SavePopoutsOwned writes old-Tauri-compatible `popouts.json` via the same
// two-rename protocol and authoritative writer tracking as SaveWindowsOwned.
func SavePopoutsOwned(proof OwnershipProof, desktopPath string, st PopoutsStore, opts WriteOptions) error {
	if st.Frames == nil {
		st.Frames = map[string]WinFrame{}
	}
	if st.Order == nil {
		st.Order = []string{}
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	uid, desktopDir, primaryPath, canonicalData, rootPath, err := resolveSavePaths(proof, desktopPath, opts)
	if err != nil {
		return err
	}
	return withDesktopLock(desktopDir, opts.Mode, canonicalData, func() error {
		return writeTwoStepLocked(PopoutsFileName, primaryPath, rootPath, raw, uid, opts)
	})
}

// RecordPopoutCloseOwned enforces the exact Tauri/Wails explicit popout close rule:
//   - Route is normalized and validated via RouteOK.
//   - Fullscreen closes NEVER overwrite a previously remembered normal frame.
//   - Non-fullscreen closes remember the final physical frame under the route,
//     bump route to the tail of Order, evict oldest past MaxRememberedPopouts
//     (200), and persist via the two-rename protocol (surfacing
//     `*PartialMirrorError` if Rename #2 fails).
func RecordPopoutCloseOwned(proof OwnershipProof, desktopPath, rawRoute string, closingFrame WinFrame, opts WriteOptions) (PopoutsStore, error) {
	route := NormalizeRoute(rawRoute)
	if !RouteOK(route) {
		return PopoutsStore{}, fmt.Errorf("%w: %q", ErrInvalidRoute, rawRoute)
	}
	uid, desktopDir, primaryPath, canonicalData, rootPath, err := resolveSavePaths(proof, desktopPath, opts)
	if err != nil {
		return PopoutsStore{}, err
	}
	var updated PopoutsStore
	err = withDesktopLock(desktopDir, opts.Mode, canonicalData, func() error {
		st, _ := LoadPopoutsOwned(proof, primaryPath)
		if st.Frames == nil {
			st.Frames = map[string]WinFrame{}
		}
		if closingFrame.Fullscreen {
			// Fullscreen close preserves prior remembered normal frame untouched.
			updated = st
			return nil
		}
		closingFrame.Fullscreen = false
		st.Frames[route] = closingFrame
		order := make([]string, 0, len(st.Order)+1)
		for _, existing := range st.Order {
			if existing != route {
				order = append(order, existing)
			}
		}
		order = append(order, route)
		for len(order) > MaxRememberedPopouts {
			evict := order[0]
			order = order[1:]
			delete(st.Frames, evict)
		}
		st.Order = order
		raw, err := json.MarshalIndent(st, "", "  ")
		if err != nil {
			return err
		}
		raw = append(raw, '\n')
		updated = st
		return writeTwoStepLocked(PopoutsFileName, primaryPath, rootPath, raw, uid, opts)
	})
	return updated, err
}

func offlineOwnership(dataDir string, opts WriteOptions) (*ProfileOwnership, error) {
	uid := uint32(os.Geteuid())
	if opts.ExpectedUID != nil {
		uid = *opts.ExpectedUID
	}
	return NewProfileOwnership(dataDir, filepath.Join(dataDir, DesktopSubdirName), uid, func() error { return nil })
}

// SaveWindowsCompat saves windows.json for sandbox/offline callers with explicit
// directory UID validation and honest two-rename mirroring.
func SaveWindowsCompat(dataDir string, reg WindowsRegistry, opts WriteOptions) error {
	proof, err := offlineOwnership(dataDir, opts)
	if err != nil {
		return err
	}
	return SaveWindowsOwned(proof, filepath.Join(dataDir, DesktopSubdirName, WindowsFileName), reg, opts)
}

// RecordWindowClose removes an explicitly closed non-last window label while
// preserving monotonic NextID (never recycling IDs) via the two-rename protocol.
func RecordWindowClose(dataDir, label string, opts WriteOptions) (WindowsRegistry, error) {
	proof, err := offlineOwnership(dataDir, opts)
	if err != nil {
		return WindowsRegistry{}, err
	}
	desktopPath := filepath.Join(dataDir, DesktopSubdirName, WindowsFileName)
	uid, desktopDir, primaryPath, canonicalData, rootPath, err := resolveSavePaths(proof, desktopPath, opts)
	if err != nil {
		return WindowsRegistry{}, err
	}
	var updated WindowsRegistry
	err = withDesktopLock(desktopDir, opts.Mode, canonicalData, func() error {
		reg, _ := LoadWindowsOwned(proof, primaryPath)
		reg = SanitizeRegistry(reg)
		kept := make([]WinFrame, 0, len(reg.Windows))
		for _, f := range reg.Windows {
			if f.Label != label {
				kept = append(kept, f)
			}
		}
		reg.Windows = kept
		raw, err := json.MarshalIndent(reg, "", "  ")
		if err != nil {
			return err
		}
		raw = append(raw, '\n')
		updated = reg
		return writeTwoStepLocked(WindowsFileName, primaryPath, rootPath, raw, uid, opts)
	})
	return updated, err
}

// SavePopoutsCompat saves popouts.json for sandbox/offline callers via the
// honest two-rename protocol.
func SavePopoutsCompat(dataDir string, st PopoutsStore, opts WriteOptions) error {
	proof, err := offlineOwnership(dataDir, opts)
	if err != nil {
		return err
	}
	return SavePopoutsOwned(proof, filepath.Join(dataDir, DesktopSubdirName, PopoutsFileName), st, opts)
}

// RecordPopoutClose enforces explicit popout close semantics for sandbox/offline
// callers via RecordPopoutCloseOwned.
func RecordPopoutClose(dataDir, rawRoute string, closingFrame WinFrame, opts WriteOptions) (PopoutsStore, error) {
	proof, err := offlineOwnership(dataDir, opts)
	if err != nil {
		return PopoutsStore{}, err
	}
	return RecordPopoutCloseOwned(proof, filepath.Join(dataDir, DesktopSubdirName, PopoutsFileName), rawRoute, closingFrame, opts)
}
