//go:build darwin || linux

// Package profilestore owns the host's stable named WebKit store selection.
// It never reads/copies WebKit databases and never certifies native configuration.
package profilestore

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

const recordName = "desktop-webkit-profile.json"
const lockName = "desktop-webkit-profile.lock"

type record struct {
	Version    int    `json:"version"`
	Directory  string `json:"directory"`
	Identifier string `json:"identifier"`
}

// Profile keeps its original directory/lock descriptors for the shell lifetime.
// Its UUID selects a store; actual WKWebView.configuration still needs native
// verification before attaching any local view or granting import authority.
type Profile struct {
	mu                    sync.Mutex
	root, lock            *os.File
	rootInfo, lockInfo    os.FileInfo
	directory, identifier string
	closed                bool
}

// Identity binds the native-store owner to the backend's selected NEW profile.
// It is host-only authority metadata, never supplied by a webview.
type Identity struct {
	Device, Inode uint64
	UID           uint32
}

func (p *Profile) Identity() (Identity, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.validateLocked(); err != nil {
		return Identity{}, err
	}
	var info unix.Stat_t
	if err := unix.Fstat(int(p.root.Fd()), &info); err != nil {
		return Identity{}, err
	}
	return Identity{Device: uint64(info.Dev), Inode: uint64(info.Ino), UID: info.Uid}, nil
}

func randomIdentifier() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	value[6] = value[6]&0x0f | 0x40
	value[8] = value[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", value[:4], value[4:6], value[6:8], value[8:10], value[10:]), nil
}

func canonicalIdentifier(value string) (string, error) {
	value = strings.ToLower(value)
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return "", errors.New("profile store identifier must be a nonzero UUIDv4")
	}
	for i, c := range value {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return "", errors.New("invalid profile store UUID")
		}
	}
	if value[14] != '4' || !strings.ContainsRune("89ab", rune(value[19])) {
		return "", errors.New("profile store identifier must be UUIDv4")
	}
	return value, nil
}

func openPrivateAt(parent *os.File, name string, flags int) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	var info unix.Stat_t
	if err = unix.Fstat(fd, &info); err != nil || info.Mode&unix.S_IFMT != unix.S_IFREG || info.Mode&0777 != 0600 || info.Uid != uint32(os.Getuid()) || info.Nlink != 1 {
		_ = file.Close()
		return nil, errors.Join(err, errors.New("profile store entry must be owned regular0600 with one link"))
	}
	return file, nil
}

// Open accepts the host's already-owned profile directory, not a JS UUID or
// data-store path. Existing aliases resolve to the same lifetime lock.
func Open(dataDir string) (*Profile, error) {
	if !filepath.IsAbs(dataDir) {
		return nil, errors.New("profile store requires absolute owned data directory")
	}
	directory, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open(directory, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	p := &Profile{root: os.NewFile(uintptr(fd), directory), directory: directory}
	failed := true
	defer func() {
		if failed {
			_ = p.Close()
		}
	}()
	p.rootInfo, err = p.root.Stat()
	if err != nil {
		return nil, err
	}
	var rootStat unix.Stat_t
	if err = unix.Fstat(fd, &rootStat); err != nil || rootStat.Uid != uint32(os.Getuid()) || p.rootInfo.Mode().Perm()&0077 != 0 {
		return nil, errors.Join(err, errors.New("profile store directory must remain owned and private"))
	}
	p.lock, err = openPrivateAt(p.root, lockName, unix.O_RDWR|unix.O_CREAT)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(p.lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, fmt.Errorf("desktop profile store is already owned or cannot be locked: %w", err)
	}
	p.lockInfo, err = p.lock.Stat()
	if err != nil {
		return nil, err
	}
	value, err := p.readRecord()
	if errors.Is(err, unix.ENOENT) {
		identifier, e := randomIdentifier()
		if e != nil {
			return nil, e
		}
		value = record{Version: 1, Directory: directory, Identifier: identifier}
		if err = p.writeRecord(value); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	p.identifier = value.Identifier
	if err = p.validateLocked(); err != nil {
		return nil, err
	}
	failed = false
	return p, nil
}

func (p *Profile) readRecord() (record, error) {
	var value record
	file, err := openPrivateAt(p.root, recordName, unix.O_RDONLY)
	if err != nil {
		return value, err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return value, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, 2049))
	if err != nil {
		return value, err
	}
	if len(raw) > 2048 {
		return value, errors.New("profile store record exceeds its size bound")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&value); err != nil {
		return value, err
	}
	if err = decoder.Decode(new(any)); err != io.EOF {
		return value, errors.New("profile store record contains trailing data")
	}
	id, err := canonicalIdentifier(value.Identifier)
	if err != nil || id != value.Identifier || value.Version != 1 || value.Directory != p.directory {
		return value, errors.Join(err, errors.New("profile store record is invalid or belongs to another profile"))
	}
	after, err := file.Stat()
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return value, errors.Join(err, errors.New("profile store record changed during read"))
	}
	current, err := openPrivateAt(p.root, recordName, unix.O_RDONLY)
	if err != nil {
		return value, err
	}
	defer current.Close()
	currentInfo, err := current.Stat()
	if err != nil || !os.SameFile(before, currentInfo) {
		return value, errors.Join(err, errors.New("profile store record incarnation changed"))
	}
	return value, nil
}

func (p *Profile) writeRecord(value record) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	name := ".desktop-webkit-profile-" + value.Identifier
	file, err := openPrivateAt(p.root, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL)
	if err != nil {
		return err
	}
	defer file.Close()
	defer unix.Unlinkat(int(p.root.Fd()), name, 0)
	if _, err = file.Write(raw); err != nil {
		return err
	}
	if err = file.Sync(); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	// Never replace an existing identity. Publication of this private complete
	// record is atomic; a later directory fsync error fails this startup closed.
	if err = unix.Linkat(int(p.root.Fd()), name, int(p.root.Fd()), recordName, 0); err != nil {
		return err
	}
	if err = unix.Unlinkat(int(p.root.Fd()), name, 0); err != nil {
		return err
	}
	return p.root.Sync()
}

func (p *Profile) validateLocked() error {
	if p.closed || p.root == nil || p.lock == nil {
		return errors.New("profile store owner is closed")
	}
	current, err := os.Lstat(p.directory)
	if err != nil || !os.SameFile(p.rootInfo, current) || current.Mode().Perm()&0077 != 0 {
		return errors.Join(err, errors.New("profile directory incarnation or private mode changed"))
	}
	lock, err := openPrivateAt(p.root, lockName, unix.O_RDONLY)
	if err != nil {
		return err
	}
	info, statErr := lock.Stat()
	_ = lock.Close()
	if statErr != nil || !os.SameFile(p.lockInfo, info) {
		return errors.Join(statErr, errors.New("profile lock incarnation changed"))
	}
	value, err := p.readRecord()
	if err != nil {
		return err
	}
	if value.Identifier != p.identifier {
		return errors.New("profile store selection changed while owned")
	}
	return nil
}

func (p *Profile) Identifier() string { p.mu.Lock(); defer p.mu.Unlock(); return p.identifier }
func (p *Profile) Validate() error    { p.mu.Lock(); defer p.mu.Unlock(); return p.validateLocked() }

// VerifyNativeIdentifier checks a native observation against the selection.
// A matching string alone grants no import authority: the host must additionally
// invoke its original native WK store validator on the AppKit main thread.
func (p *Profile) VerifyNativeIdentifier(actual string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.validateLocked(); err != nil {
		return err
	}
	identifier, err := canonicalIdentifier(actual)
	if err != nil || identifier != p.identifier {
		return errors.Join(err, errors.New("native WebKit store does not match owned profile"))
	}
	return nil
}

// Close releases descriptors but never unlinks the lifetime lock or UUID record.
func (p *Profile) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	var err error
	if p.lock != nil {
		err = p.lock.Close()
		p.lock = nil
	}
	if p.root != nil {
		err = errors.Join(err, p.root.Close())
		p.root = nil
	}
	return err
}
