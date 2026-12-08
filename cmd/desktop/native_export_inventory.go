package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"otto/internal/adoption"
	"path/filepath"
	"strings"
	"syscall"
)

// The host must account for every source DB directory in the selected verified
// origin. An incomplete caller list is a conflict, never an empty-history hint.
func nativeExportVerifyInventory(ctx context.Context, options nativeExportCaptureOptions) (adoption.IndexedDBOriginVerification, error) {
	var empty adoption.IndexedDBOriginVerification
	if !filepath.IsAbs(options.Origins) {
		return empty, errors.New("native export explicit copied origin selection required")
	}
	if e := nativeExportOwnedDirectory(options.Origins); e != nil {
		return empty, e
	}
	binding, e := adoption.VerifyIndexedDBOrigin(ctx, options.Origins, options.TopDirectory, options.ClientDirectory, "little")
	if e != nil {
		return empty, e
	}
	expected := map[string]bool{}
	for _, selection := range options.Stores {
		relative := selection.DatabaseRelative
		if relative == "" || relative == "." || filepath.IsAbs(relative) || filepath.Clean(relative) != relative {
			return empty, errors.New("native export exact source database path required")
		}
		for _, part := range strings.Split(relative, string(os.PathSeparator)) {
			if part == "" || part == "." || part == ".." {
				return empty, errors.New("native export source database traversal refused")
			}
		}
		if expected[relative] {
			return empty, errors.New("native export duplicate source database selection")
		}
		expected[relative] = true
	}
	directory := filepath.Join(options.Origins, options.TopDirectory, options.ClientDirectory, "IndexedDB")
	if _, e = os.Lstat(directory); os.IsNotExist(e) {
		if len(expected) == 0 {
			return binding, nil
		}
		return empty, errors.New("native export selected database inventory missing")
	} else if e != nil {
		return empty, e
	}
	if e = nativeExportOwnedDirectory(directory); e != nil {
		return empty, e
	}
	actual := map[string]bool{}
	e = filepath.WalkDir(directory, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		info, e := os.Lstat(path)
		if e != nil {
			return e
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != uint32(os.Getuid()) || entry.Type()&os.ModeSymlink != 0 {
			return errors.New("native export source inventory ownership unproved")
		}
		if info.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return errors.New("native export source inventory unsupported entry")
		}
		name := entry.Name()
		if name == "IndexedDB.sqlite3" {
			relative, e := filepath.Rel(directory, filepath.Dir(path))
			if e != nil {
				return e
			}
			actual[relative] = true
			return nil
		}
		if name == "IndexedDB.sqlite3-wal" || name == "IndexedDB.sqlite3-shm" || nativeExportBlobName.MatchString(name) {
			return nil
		}
		return errors.New("native export source inventory unsupported payload")
	})
	if e != nil {
		return empty, e
	}
	if len(actual) != len(expected) {
		return empty, errors.New("native export unselected source database conflict")
	}
	for relative := range actual {
		if !expected[relative] {
			return empty, errors.New("native export unselected source database conflict")
		}
	}
	return binding, nil
}
