package adoption

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

// CapturedOwner owns ONE independently captured generation. It makes no claim
// that the original app/daemon has stopped, and never opens/locks/signals them.
// Descriptor custody and an immutable receipt flock are independent of journal
// transactions and the target app's separate native/profile lifetime fences.
type CapturedOwner struct {
	mu                                sync.Mutex
	directory, generation, receiptSHA string
	uid                               uint32
	profileIdentity                   ProfileIdentity
	directories                       []capturedDirectory
	files                             []capturedFile
	receipt                           *os.File
	borrowed                          int
	closed                            bool
}
type capturedDirectory struct {
	file *os.File
	info os.FileInfo
}
type capturedFile struct {
	file         *os.File
	info         os.FileInfo
	parent       int
	name, digest string
}

// Borrowed owners stay strongly reachable even if a caller drops its pointer or
// tries Close too early; os.File finalizers must not release a live target fence.
var retainedCapturedOwners sync.Map

func (p *Prepared) AcquireCapturedOwner(ctx context.Context) (owner *CapturedOwner, err error) {
	if p == nil || ctx == nil {
		return nil, errors.New("captured generation and lifetime are required")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	unlock, err := p.lockJournal(ctx)
	if err != nil {
		return nil, err
	}
	if p.journal.Phase == "blocked" {
		unlock()
		return nil, errRecovery
	}
	if err = p.checkIdentity(); err != nil {
		unlock()
		return nil, err
	}
	selection := p.receipt.Selection
	receiptVersion := p.receipt.Version
	directory, receiptSHA := p.directory, p.receiptSHA
	archive := make(map[string]string, len(p.receipt.Archive))
	for name, value := range p.receipt.Archive {
		archive[name] = value
	}
	unlock()
	archiveNames, shapeErr := preparedArchiveNames(receiptVersion)
	if !digestPattern.MatchString(receiptSHA) || shapeErr != nil || len(archive) != len(archiveNames) {
		return nil, errRecovery
	}
	owner = &CapturedOwner{directory: directory, generation: selection.Generation, receiptSHA: receiptSHA, uid: selection.OwnerUID, profileIdentity: selection.ProfileIdentity}
	defer func() {
		if err != nil {
			_ = owner.closeLocked()
			owner = nil
		}
	}()
	root, err := owner.openDirectory(directory)
	if err != nil {
		return owner, err
	}
	receipt, err := owner.openFile(root, "prepared.json", receiptSHA)
	if err != nil {
		return owner, err
	}
	owner.receipt = receipt
	// No creation/unlink: this is the actual immutable receipt inode installed by
	// Prepare, separate from replaceable journal.json and its transaction lock.
	if err = unix.Flock(int(receipt.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return owner, fmt.Errorf("captured generation already owned or cannot be locked: %w", err)
	}
	selectionDir, err := owner.openDirectory(filepath.Join(directory, "selection"))
	if err != nil {
		return owner, err
	}
	if _, err = owner.openDirectory(p.ProfileDirectory()); err != nil {
		return owner, err
	}
	for _, name := range archiveNames {
		pin := archive[name]
		if !digestPattern.MatchString(pin) {
			return owner, errRecovery
		}
		if _, err = owner.openFile(selectionDir, name, pin); err != nil {
			return owner, err
		}
	}
	if err = owner.assertLocked(ctx, selection.Generation); err != nil {
		return owner, err
	}
	return owner, nil
}
func (o *CapturedOwner) openDirectory(path string) (*os.File, error) {
	if err := canonicalPath(path); err != nil {
		return nil, err
	}
	before, err := privateInfo(path, o.uid, true)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil || !os.SameFile(before, info) {
		_ = file.Close()
		return nil, errRecovery
	}
	o.directories = append(o.directories, capturedDirectory{file, info})
	return file, nil
}
func (o *CapturedOwner) openFile(parent *os.File, name, pin string) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), filepath.Join(parent.Name(), name))
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || stat.Uid != o.uid || stat.Nlink != 1 {
		_ = file.Close()
		return nil, errRecovery
	}
	o.files = append(o.files, capturedFile{file: file, info: info, parent: int(parent.Fd()), name: name, digest: pin})
	return file, nil
}
func (o *CapturedOwner) assertLocked(ctx context.Context, generation string) error {
	if ctx == nil {
		return errors.New("captured proof requires a lifetime")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if o.closed || generation != o.generation {
		return errors.New("captured owner is closed or belongs to another generation")
	}
	for _, directory := range o.directories {
		current, err := privateInfo(directory.file.Name(), o.uid, true)
		if err != nil {
			return err
		}
		held, err := directory.file.Stat()
		if err != nil {
			return err
		}
		if !os.SameFile(directory.info, current) || !os.SameFile(directory.info, held) {
			return errors.New("captured directory incarnation changed")
		}
	}
	profile := o.directories[len(o.directories)-1].info
	stat, ok := profile.Sys().(*syscall.Stat_t)
	if !ok || (ProfileIdentity{Device: uint64(stat.Dev), Inode: stat.Ino}) != o.profileIdentity {
		return errRecovery
	}
	for _, entry := range o.files {
		held, err := entry.file.Stat()
		if err != nil {
			return err
		}
		if !os.SameFile(entry.info, held) || held.Size() != entry.info.Size() || held.Mode() != entry.info.Mode() || !held.ModTime().Equal(entry.info.ModTime()) {
			return errors.New("captured file changed after acquisition")
		}
		if _, err = entry.file.Seek(0, 0); err != nil {
			return err
		}
		hash := sha256.New()
		if _, err = copyContext(ctx, hash, entry.file); err != nil {
			return err
		}
		if hex.EncodeToString(hash.Sum(nil)) != entry.digest {
			return errors.New("captured generation hash mismatch")
		}
		after, err := entry.file.Stat()
		if err != nil {
			return err
		}
		if after.Size() != entry.info.Size() || after.Mode() != entry.info.Mode() || !after.ModTime().Equal(entry.info.ModTime()) {
			return errors.New("captured file changed during verification")
		}
		fd, err := unix.Openat(entry.parent, entry.name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		current := os.NewFile(uintptr(fd), entry.name)
		info, err := current.Stat()
		_ = current.Close()
		if err != nil || !os.SameFile(entry.info, info) {
			return errors.New("captured file pathname incarnation changed")
		}
	}
	return ctx.Err()
}
func (o *CapturedOwner) AssertCaptured(ctx context.Context, generation string) error {
	if o == nil {
		return errors.New("captured owner is required")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.assertLocked(ctx, generation)
}

// AssertExclusive is compatibility with the original interface name. The only
// exclusivity asserted is this retained CAPTURE, never the original application.
func (o *CapturedOwner) AssertExclusive(ctx context.Context, generation string) error {
	return o.AssertCaptured(ctx, generation)
}
func (o *CapturedOwner) AssertPrepared(ctx context.Context, p *Prepared) error {
	if o == nil || p == nil {
		return errRecovery
	}
	p.mu.Lock()
	directory, receiptSHA := p.directory, p.receiptSHA
	generation := p.receipt.Selection.Generation
	p.mu.Unlock()
	o.mu.Lock()
	defer o.mu.Unlock()
	if directory != o.directory || receiptSHA != o.receiptSHA {
		return errors.New("captured owner belongs to a different prepared target")
	}
	return o.assertLocked(ctx, generation)
}
func (o *CapturedOwner) Retain(ctx context.Context, generation string) (func() error, error) {
	if o == nil {
		return nil, errRecovery
	}
	o.mu.Lock()
	if err := o.assertLocked(ctx, generation); err != nil {
		o.mu.Unlock()
		return nil, err
	}
	o.borrowed++
	retainedCapturedOwners.Store(o, o)
	o.mu.Unlock()
	var once sync.Once
	return func() error {
		once.Do(func() {
			o.mu.Lock()
			o.borrowed--
			if o.borrowed == 0 {
				retainedCapturedOwners.Delete(o)
			}
			o.mu.Unlock()
		})
		return nil
	}, nil
}
func (o *CapturedOwner) Close() error {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil
	}
	if o.borrowed != 0 {
		retainedCapturedOwners.Store(o, o)
		return errors.New("captured owner retained: target borrowers have not positively finished")
	}
	return o.closeLocked()
}
func (o *CapturedOwner) closeLocked() error {
	if o.closed {
		return nil
	}
	o.closed = true
	var result error
	// Closing the SAME receipt descriptor releases its kernel flock; never unlink
	// a lock/receipt or reopen a replacement to manufacture release authority.
	for i := len(o.files) - 1; i >= 0; i-- {
		result = errors.Join(result, o.files[i].file.Close())
	}
	for i := len(o.directories) - 1; i >= 0; i-- {
		result = errors.Join(result, o.directories[i].file.Close())
	}
	retainedCapturedOwners.Delete(o)
	return result
}
