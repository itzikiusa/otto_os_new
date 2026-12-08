//go:build unix

package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

// RefinementRootBinding is a trusted Go-host seam, never a request DTO. Only
// Product's freshly generated fallback branch records this binding. A receipt
// is outside the writable workroot; unrestricted same-UID code is not a trust
// boundary. Existing public session requests cannot construct the context key.
type RefinementRootBinding struct{ WorkspaceID, StoryID, ThreadID, WorkID string }
type refinementReceipt struct {
	Binding                   RefinementRootBinding
	DataDir, CanonicalDataDir string
	DataDevice, DataInode     uint64
	WorkDevice, WorkInode     uint64
	Bound                     bool
}

// Only the trusted host issuers select a kind. It is not a request field
// or receipt-controlled path; legacy refinement receipt bytes stay unchanged.
type studioRootKind string

const (
	refinementStudioRoot studioRootKind = "refine"
	discoveryStudioRoot  studioRootKind = "discovery-chat"
	mockupStudioRoot     studioRootKind = "mockup_assist"
)

func (k studioRootKind) valid() bool {
	return k == refinementStudioRoot || k == discoveryStudioRoot || k == mockupStudioRoot
}
func (k studioRootKind) receiptDirectory() string {
	if k == mockupStudioRoot {
		return "mockup-authority"
	}
	if k == discoveryStudioRoot {
		return "discovery-authority"
	}
	return "refinement-authority"
}

type refinementRootKey struct{}
type refinementGrant struct {
	mu       sync.Mutex
	manager  *Manager
	kind     studioRootKind
	receipt  refinementReceipt
	cwd      string
	released bool
}

func (m *Manager) RefinementDataDirMatches(dir string) bool {
	return m != nil && filepath.IsAbs(dir) && dir == m.sandboxDataDir()
}
func refinementULID(id string) bool {
	if len(id) != 26 || id[0] > '7' {
		return false
	}
	for _, c := range id {
		if !strings.ContainsRune("0123456789ABCDEFGHJKMNPQRSTVWXYZ", c) {
			return false
		}
	}
	return true
}
func validRefinementBinding(b RefinementRootBinding) bool {
	return b.WorkspaceID != "" && b.StoryID != "" && refinementULID(b.ThreadID) && refinementULID(b.WorkID)
}
func refinementFailure() error { return errors.New("invalid refinement workroot authority") }
func refinementIdentity(f *os.File, dir bool) (unix.Stat_t, error) {
	var s unix.Stat_t
	if e := unix.Fstat(int(f.Fd()), &s); e != nil {
		return s, e
	}
	if s.Uid != uint32(os.Getuid()) || (dir && s.Mode&unix.S_IFMT != unix.S_IFDIR) || (!dir && (s.Mode&unix.S_IFMT != unix.S_IFREG || s.Nlink != 1 || s.Mode&077 != 0)) {
		return s, refinementFailure()
	}
	return s, nil
}
func refinementDirectory(parent *os.File, name string, create bool, mode uint32) (*os.File, error) {
	if create {
		if e := unix.Mkdirat(int(parent.Fd()), name, mode); e != nil && !errors.Is(e, unix.EEXIST) {
			return nil, e
		}
	}
	fd, e := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(fd), name)
	if _, e = refinementIdentity(f, true); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}
func (m *Manager) refinementData() (*os.File, refinementReceipt, error) {
	r := refinementReceipt{DataDir: m.sandboxDataDir()}
	if !filepath.IsAbs(r.DataDir) {
		return nil, r, refinementFailure()
	}
	real, e := filepath.EvalSymlinks(r.DataDir)
	if e != nil {
		return nil, r, e
	}
	r.CanonicalDataDir = real
	f, e := os.Open(real)
	if e != nil {
		return nil, r, e
	}
	s, e := refinementIdentity(f, true)
	if e != nil {
		f.Close()
		return nil, r, e
	}
	r.DataDevice, r.DataInode = uint64(s.Dev), uint64(s.Ino)
	return f, r, nil
}
func refinementReceiptDir(data *os.File, create bool, kind studioRootKind) (*os.File, error) {
	p, e := refinementDirectory(data, "product", create, 0777)
	if e != nil {
		return nil, e
	}
	defer p.Close()
	d, e := refinementDirectory(p, kind.receiptDirectory(), create, 0700)
	if e != nil {
		return nil, e
	}
	s, e := refinementIdentity(d, true)
	if e != nil || s.Mode&077 != 0 {
		d.Close()
		return nil, refinementFailure()
	}
	return d, nil
}
func readRefinementReceipt(dir *os.File, id string) (refinementReceipt, error) {
	var r refinementReceipt
	fd, e := unix.Openat(int(dir.Fd()), id+".json", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if e != nil {
		return r, e
	}
	f := os.NewFile(uintptr(fd), id)
	defer f.Close()
	if _, e = refinementIdentity(f, false); e != nil {
		return r, e
	}
	raw, e := io.ReadAll(io.LimitReader(f, 16385))
	if e != nil {
		return r, e
	}
	if len(raw) > 16384 {
		return r, refinementFailure()
	}
	e = json.Unmarshal(raw, &r)
	return r, e
}
func writeRefinementReceipt(dir *os.File, id string, r refinementReceipt, initial bool) error {
	raw, e := json.Marshal(r)
	if e != nil {
		return e
	}
	// The directory is private and descriptor-anchored. Create exclusively; bind
	// an existing receipt atomically only after its exact original is validated.
	temp := ".receipt-" + id + "-" + r.Binding.WorkID
	fd, e := unix.Openat(int(dir.Fd()), temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if e != nil {
		return e
	}
	defer unix.Unlinkat(int(dir.Fd()), temp, 0)
	f := os.NewFile(uintptr(fd), temp)
	e = f.Chmod(0600)
	if e == nil {
		_, e = f.Write(raw)
	}
	if e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	if initial {
		// linkat is an atomic no-overwrite publication, unlike Rename.
		e = unix.Linkat(int(dir.Fd()), temp, int(dir.Fd()), id+".json", 0)
	} else {
		e = unix.Renameat(int(dir.Fd()), temp, int(dir.Fd()), id+".json")
	}
	if e != nil {
		return e
	}
	return dir.Sync()
}

// RecordRefinementRoot persists only the generated fallback provenance. It
// does not create the workroot or grant session admission.
func (m *Manager) RecordRefinementRoot(ctx context.Context, b RefinementRootBinding) error {
	return m.recordStudioRoot(ctx, b, refinementStudioRoot)
}
func (m *Manager) recordStudioRoot(ctx context.Context, b RefinementRootBinding, kind studioRootKind) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if !kind.valid() || !validRefinementBinding(b) {
		return refinementFailure()
	}
	data, r, e := m.refinementData()
	if e != nil {
		return e
	}
	defer data.Close()
	r.Binding = b
	dir, e := refinementReceiptDir(data, true, kind)
	if e != nil {
		return e
	}
	defer dir.Close()
	if old, e := readRefinementReceipt(dir, b.ThreadID); e == nil {
		if old.Binding == b && old.DataDir == r.DataDir && old.CanonicalDataDir == r.CanonicalDataDir && old.DataDevice == r.DataDevice && old.DataInode == r.DataInode {
			return nil
		}
		return refinementFailure()
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	return writeRefinementReceipt(dir, b.ThreadID, r, true)
}
func openRefinementWork(data *os.File, id string, create bool, kind studioRootKind) (*os.File, error) {
	p, e := refinementDirectory(data, "product", false, 0)
	if e != nil {
		return nil, e
	}
	defer p.Close()
	root, e := refinementDirectory(p, string(kind), create, 0777)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	return refinementDirectory(root, id, create, 0777)
}
func (m *Manager) loadStudioRoot(b RefinementRootBinding, cwd string, prepare bool, kind studioRootKind) (refinementReceipt, string, error) {
	var zero refinementReceipt
	if !kind.valid() || !validRefinementBinding(b) {
		return zero, "", refinementFailure()
	}
	expected := studioRawWork(m.sandboxDataDir(), b.WorkID, kind)
	if cwd != expected {
		return zero, "", refinementFailure()
	}
	data, current, e := m.refinementData()
	if e != nil {
		return zero, "", e
	}
	defer data.Close()
	dir, e := refinementReceiptDir(data, false, kind)
	if e != nil {
		return zero, "", e
	}
	defer dir.Close()
	r, e := readRefinementReceipt(dir, b.ThreadID)
	if e != nil {
		return zero, "", e
	}
	// Mockup provenance is born bound after exclusive host creation. It may
	// never use the legacy chat/refinement first-bind path for existing files.
	if kind == mockupStudioRoot && !r.Bound {
		return zero, "", refinementFailure()
	}
	if r.Binding != b || r.DataDir != current.DataDir || r.CanonicalDataDir != current.CanonicalDataDir || r.DataDevice != current.DataDevice || r.DataInode != current.DataInode {
		return zero, "", refinementFailure()
	}
	work, e := openRefinementWork(data, b.WorkID, prepare, kind)
	if e != nil {
		return zero, "", e
	}
	defer work.Close()
	st, e := refinementIdentity(work, true)
	if e != nil {
		return zero, "", e
	}
	if r.Bound && (r.WorkDevice != uint64(st.Dev) || r.WorkInode != uint64(st.Ino)) {
		return zero, "", refinementFailure()
	}
	if !r.Bound {
		r.Bound = true
		r.WorkDevice = uint64(st.Dev)
		r.WorkInode = uint64(st.Ino)
		if e = writeRefinementReceipt(dir, b.ThreadID, r, false); e != nil {
			return zero, "", e
		}
	}
	return r, filepath.Join(current.CanonicalDataDir, "product", string(kind), b.WorkID), nil
}

// RefinementRootContext grants only the current joined turn. The caller must
// revoke after the owned managed turn (including retained startup) has joined.
func (m *Manager) RefinementRootContext(ctx context.Context, b RefinementRootBinding, cwd string) (context.Context, func(), error) {
	return m.studioRootContext(ctx, b, cwd, refinementStudioRoot)
}
func (m *Manager) studioRootContext(ctx context.Context, b RefinementRootBinding, cwd string, kind studioRootKind) (context.Context, func(), error) {
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	r, real, e := m.loadStudioRoot(b, cwd, false, kind)
	if e != nil {
		return nil, nil, e
	}
	g := &refinementGrant{manager: m, kind: kind, receipt: r, cwd: real}
	return context.WithValue(ctx, refinementRootKey{}, g), func() { g.mu.Lock(); g.released = true; g.mu.Unlock() }, nil
}
func (m *Manager) refinementRoot(ctx context.Context, workspace, cwd string) string {
	g, _ := ctx.Value(refinementRootKey{}).(*refinementGrant)
	if g == nil {
		return ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.kind.valid() || g.manager != m || g.released || g.receipt.Binding.WorkspaceID != workspace || (cwd != g.cwd && cwd != studioRawWork(g.receipt.DataDir, g.receipt.Binding.WorkID, g.kind)) {
		return ""
	}
	r, real, e := m.loadStudioRoot(g.receipt.Binding, studioRawWork(g.receipt.DataDir, g.receipt.Binding.WorkID, g.kind), false, g.kind)
	if e != nil || r.WorkDevice != g.receipt.WorkDevice || r.WorkInode != g.receipt.WorkInode || real != g.cwd {
		return ""
	}
	return g.cwd
}

func refinementRawWork(root, id string) string { return studioRawWork(root, id, refinementStudioRoot) }
func studioRawWork(root, id string, kind studioRootKind) string {
	if !strings.HasSuffix(root, string(os.PathSeparator)) {
		root += string(os.PathSeparator)
	}
	return root + "product/" + string(kind) + "/" + id
}

// PrepareRefinementRoot creates only the descriptor-anchored owned fallback,
// after validating its durable mint. No symlink parent is traversed even before
// the managed session admission check. It grants no permission by itself.
func (m *Manager) PrepareRefinementRoot(ctx context.Context, b RefinementRootBinding, cwd string) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	_, _, e := m.loadStudioRoot(b, cwd, true, refinementStudioRoot)
	return e
}
