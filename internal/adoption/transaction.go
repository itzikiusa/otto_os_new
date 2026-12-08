package adoption

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// lockJournal serializes both in-process handles and independent Prepared
// descriptors. The lock inode is immutable and receipt-pinned; journal.json is
// atomically replaced, so locking the journal's replaceable inode is unsafe.
// Callers release this transaction before invoking any owner/readiness callback.
func (p *Prepared) lockJournal(ctx context.Context) (func(), error) {
	p.mu.Lock()
	fail := func(err error) (func(), error) { p.mu.Unlock(); return nil, err }
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if err := p.checkIdentity(); err != nil {
		return fail(err)
	}
	path := filepath.Join(p.directory, ".journal.lock")
	before, err := privateInfo(path, p.receipt.Selection.OwnerUID, false)
	if err != nil {
		return fail(err)
	}
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fail(err)
	}
	file := os.NewFile(uintptr(fd), path)
	held, err := file.Stat()
	if err != nil || !os.SameFile(before, held) {
		file.Close()
		return fail(errRecovery)
	}
	stat, ok := held.Sys().(*syscall.Stat_t)
	if !ok || (ProfileIdentity{Device: uint64(stat.Dev), Inode: stat.Ino}) != p.receipt.JournalLockIdentity {
		file.Close()
		return fail(errRecovery)
	}
	for {
		err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			file.Close()
			return fail(err)
		}
		timer := time.NewTimer(5 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			file.Close()
			return fail(ctx.Err())
		case <-timer.C:
		}
	}
	release := func() { _ = syscall.Flock(fd, syscall.LOCK_UN); _ = file.Close(); p.mu.Unlock() }
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(held, after) {
		release()
		return nil, errRecovery
	}
	raw, err := readRegular(filepath.Join(p.directory, "journal.json"), p.receipt.Selection.OwnerUID)
	if err != nil {
		release()
		return nil, err
	}
	var current journalRecord
	if err = json.Unmarshal(raw, &current); err != nil {
		release()
		return nil, errRecovery
	}
	old := p.journal
	p.journal = current
	if err = p.validateJournal(); err != nil {
		p.journal = old
		release()
		return nil, err
	}
	return release, nil
}
