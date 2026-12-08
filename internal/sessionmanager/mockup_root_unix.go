//go:build unix

package sessionmanager

import (
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"sync"
)

// PrepareMockupRoot exclusively creates new host scratch or verifies a previous
// bound generation. Unlike fallback chat roots, an existing path cannot be
// converted into provenance by recording a new receipt for it.
func (m *Manager) PrepareMockupRoot(ctx context.Context, b MockupRootBinding, cwd string) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	binding := b.sharedBinding()
	if !validRefinementBinding(binding) || cwd != studioRawWork(m.sandboxDataDir(), b.AttachmentID, mockupStudioRoot) {
		return refinementFailure()
	}
	data, current, e := m.refinementData()
	if e != nil {
		return e
	}
	defer data.Close()
	receipts, e := refinementReceiptDir(data, true, mockupStudioRoot)
	if e != nil {
		return e
	}
	defer receipts.Close()
	if old, e := readRefinementReceipt(receipts, b.AttachmentID); e == nil {
		if !old.Bound {
			return refinementFailure()
		}
		_, _, e = m.loadStudioRoot(binding, cwd, false, mockupStudioRoot)
		return e
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	product, e := refinementDirectory(data, "product", false, 0)
	if e != nil {
		return e
	}
	defer product.Close()
	root, e := refinementDirectory(product, string(mockupStudioRoot), true, 0777)
	if e != nil {
		return e
	}
	defer root.Close()
	// EEXIST is a denial, never an invitation to adopt manual or linked scratch.
	if e = unix.Mkdirat(int(root.Fd()), b.AttachmentID, 0777); e != nil {
		return e
	}
	work, e := refinementDirectory(root, b.AttachmentID, false, 0)
	if e != nil {
		return e
	}
	defer work.Close()
	st, e := refinementIdentity(work, true)
	if e != nil {
		return e
	}
	current.Binding = binding
	current.Bound = true
	current.WorkDevice = uint64(st.Dev)
	current.WorkInode = uint64(st.Ino)
	if e = ctx.Err(); e == nil {
		e = writeRefinementReceipt(receipts, b.AttachmentID, current, true)
	}
	if e != nil {
		// Remove only an empty generation whose descriptor identity still matches.
		var present unix.Stat_t
		if unix.Fstatat(int(root.Fd()), b.AttachmentID, &present, unix.AT_SYMLINK_NOFOLLOW) == nil && present.Dev == st.Dev && present.Ino == st.Ino {
			_ = unix.Unlinkat(int(root.Fd()), b.AttachmentID, unix.AT_REMOVEDIR)
		}
	}
	return e
}
func (m *Manager) MockupRootContext(ctx context.Context, b MockupRootBinding, cwd string) (context.Context, func(), error) {
	granted, release, e := m.studioRootContext(ctx, b.sharedBinding(), cwd, mockupStudioRoot)
	if e != nil {
		return nil, nil, e
	}
	g := granted.Value(refinementRootKey{}).(*refinementGrant)
	var once sync.Once
	return granted, func() { once.Do(func() { release(); m.retireRemovedMockupRoot(b, g.receipt) }) }, nil
}

// Source failed turns remove scratch after joining. Only then may that exact
// receipt retire so a retry can create a new generation at the source path.
// Successful scratch retains provenance; replacements never become authority.
func (m *Manager) retireRemovedMockupRoot(b MockupRootBinding, owned refinementReceipt) {
	data, current, e := m.refinementData()
	if e != nil {
		return
	}
	defer data.Close()
	if current.DataDir != owned.DataDir || current.CanonicalDataDir != owned.CanonicalDataDir || current.DataDevice != owned.DataDevice || current.DataInode != owned.DataInode {
		return
	}
	product, e := refinementDirectory(data, "product", false, 0)
	if e != nil {
		return
	}
	defer product.Close()
	root, e := refinementDirectory(product, string(mockupStudioRoot), false, 0)
	if e != nil {
		return
	}
	defer root.Close()
	var st unix.Stat_t
	if e = unix.Fstatat(int(root.Fd()), b.AttachmentID, &st, unix.AT_SYMLINK_NOFOLLOW); !errors.Is(e, unix.ENOENT) {
		return
	}
	receipts, e := refinementReceiptDir(data, false, mockupStudioRoot)
	if e != nil {
		return
	}
	defer receipts.Close()
	saved, e := readRefinementReceipt(receipts, b.AttachmentID)
	if e != nil || saved != owned {
		return
	}
	if unix.Unlinkat(int(receipts.Fd()), b.AttachmentID+".json", 0) == nil {
		_ = receipts.Sync()
	}
}
