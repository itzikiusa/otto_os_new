package recap

import (
	"errors"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

func disk(err error) error {
	return core.Error{Kind: core.Internal, Detail: "Recap archive: " + err.Error()}
}

func validID(id string) error {
	if _, err := uuid.Parse(id); err != nil {
		return core.Error{Kind: core.Invalid, Detail: "Invalid archive identifier"}
	}
	return nil
}

// regular preserves the source helper's narrower symlink-only check. Directory
// callers use it as well; fileRevision separately requires a regular file.
func regular(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return disk(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return core.Error{Kind: core.Forbidden, Detail: "Archive symlinks are not supported"}
	}
	return nil
}

// fileRevision never opens, parses, hashes or indexes an archive body.
func fileRevision(path string) (*string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, disk(err)
	}
	if !info.Mode().IsRegular() {
		return nil, core.Error{Kind: core.Forbidden, Detail: "Archive files must be regular files"}
	}
	value := statRevision(info)
	return &value, nil
}

func privateDir(path string) error {
	if err := os.Chmod(path, 0700); err != nil {
		return disk(err)
	}
	return nil
}

// atomicWrite preserves source ordering: exclusive private temporary creation,
// complete write, data sync, rename. Failed operations may leave the source-style
// temporary file; successful operations never publish a partial body.
func atomicWrite(path string, body []byte) error {
	temp := strings.TrimSuffix(path, filepath.Ext(path)) + "." + uuid.NewString() + ".tmp"
	f, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return disk(err)
	}
	defer f.Close()
	if _, err := f.Write(body); err != nil {
		return disk(err)
	}
	if err := f.Sync(); err != nil {
		return disk(err)
	}
	if err := os.Rename(temp, path); err != nil {
		return disk(err)
	}
	return nil
}
