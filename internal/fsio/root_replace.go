package fsio

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"otto/internal/core"
)

var ErrRootFileChanged = errors.New("file changed before replacement")

// SameFileVersion checks the existing inode and metadata observed by the caller.
func SameFileVersion(before, current os.FileInfo) bool {
	return os.SameFile(before, current) && before.Size() == current.Size() &&
		before.ModTime().Equal(current.ModTime()) && before.Mode() == current.Mode()
}

// ReplaceRootFile atomically replaces one observed regular file. It uses the
// caller's opened parent for staging, cleanup and rename, with a final version
// check before publication. The caller serializes concurrent writes it owns.
func ReplaceRootFile(ctx context.Context, parent *os.Root, name, content string, before os.FileInfo) error {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || !before.Mode().IsRegular() {
		return os.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	temp := ".otto-save-" + core.NewID()
	file, err := parent.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create temporary save file: %w", err)
	}
	defer parent.Remove(temp)
	if _, err = file.WriteString(content); err == nil {
		err = file.Chmod(before.Mode().Perm())
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("prepare temporary save file: %w", err)
	}
	current, err := parent.Lstat(name)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !SameFileVersion(before, current)) {
		return ErrRootFileChanged
	}
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return parent.Rename(temp, name)
}
