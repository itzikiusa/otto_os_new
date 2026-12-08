//go:build darwin || linux

package profilestore

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ReadOnlyMetadataFiles validates the two persisted host metadata entries using
// the SAME private-file and record decoder as Open. It creates nothing, takes
// no flock and does not mint an owned Profile or certify a native WK store.
// Its result is only a narrow file-class admission for inert-copy recovery.
// Incomplete or malformed metadata remains an explicit recovery error.
func ReadOnlyMetadataFiles(dataDir string) ([]string, error) {
	if !filepath.IsAbs(dataDir) {
		return nil, errors.New("profile metadata requires absolute owned directory")
	}
	directory, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open(directory, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	root := os.NewFile(uintptr(fd), directory)
	defer root.Close()
	info, err := root.Stat()
	if err != nil {
		return nil, err
	}
	var stat unix.Stat_t
	if err = unix.Fstat(fd, &stat); err != nil || stat.Uid != uint32(os.Getuid()) || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("profile metadata directory must be private and owned")
	}
	entries := map[string]os.FileInfo{}
	for _, name := range []string{recordName, lockName} {
		file, openErr := openPrivateAt(root, name, unix.O_RDONLY)
		if errors.Is(openErr, unix.ENOENT) {
			continue
		}
		if openErr != nil {
			return nil, openErr
		}
		held, statErr := file.Stat()
		closeErr := file.Close()
		if statErr != nil || closeErr != nil {
			return nil, errors.Join(statErr, closeErr)
		}
		entries[name] = held
	}
	if len(entries) == 0 {
		return nil, nil
	}
	if len(entries) != 2 {
		return nil, errors.New("profile metadata pair is incomplete; recovery required")
	}
	// Reuse the existing decoder, including exact format version, no unknown or
	// trailing fields, canonical directory binding and canonical UUIDv4 checks.
	probe := &Profile{root: root, rootInfo: info, directory: directory}
	if _, err = probe.readRecord(); err != nil {
		return nil, err
	}
	for _, name := range []string{recordName, lockName} {
		file, openErr := openPrivateAt(root, name, unix.O_RDONLY)
		if openErr != nil {
			return nil, openErr
		}
		current, statErr := file.Stat()
		closeErr := file.Close()
		before := entries[name]
		if statErr != nil || closeErr != nil || !os.SameFile(before, current) || before.Size() != current.Size() || !before.ModTime().Equal(current.ModTime()) {
			return nil, errors.New("profile metadata changed during read")
		}
	}
	current, err := os.Lstat(directory)
	if err != nil || !os.SameFile(info, current) || current.Mode().Perm()&0077 != 0 {
		return nil, errors.New("profile metadata directory changed during read")
	}
	return []string{recordName, lockName}, nil
}
