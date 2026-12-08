package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"otto/internal/adoption"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

var nativeExportBlobName = regexp.MustCompile(`^[1-9][0-9]*\.blob$`)

func nativeExportSourceDigest(ctx context.Context, path string) (string, error) {
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return "", e
	}
	defer f.Close()
	before, e := f.Stat()
	if e != nil {
		return "", e
	}
	if !before.Mode().IsRegular() {
		return "", errors.New("native export regular capture file required")
	}
	digest := sha256.New()
	if _, e = io.Copy(digest, &nativeExportContextReader{ctx: ctx, reader: f}); e != nil {
		return "", e
	}
	after, e := f.Stat()
	if e != nil {
		return "", e
	}
	named, e := os.Lstat(path)
	if e != nil {
		return "", e
	}
	if !os.SameFile(before, after) || !os.SameFile(after, named) || !named.Mode().IsRegular() || before.Size() != after.Size() || after.Size() != named.Size() || !before.ModTime().Equal(after.ModTime()) || !after.ModTime().Equal(named.ModTime()) {
		return "", errors.New("native export private capture file changed")
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
func nativeExportCloneChecked(ctx context.Context, source, target, expectedSHA string) error {
	before, e := nativeExportSourceDigest(ctx, source)
	if e != nil {
		return e
	}
	if expectedSHA != "" && before != expectedSHA {
		return errors.New("native export capture digest mismatch")
	}
	if e = nativeExportCloneFile(source, target); e != nil {
		return e
	}
	if e = os.Chmod(target, 0600); e != nil {
		return e
	}
	copied, e := nativeExportSourceDigest(ctx, target)
	if e != nil {
		return e
	}
	after, e := nativeExportSourceDigest(ctx, source)
	if e != nil {
		return e
	}
	if copied != before || after != before {
		return errors.New("native export private clone generation changed")
	}
	return nil
}
func nativeExportInstallCaptures(ctx context.Context, owner *nativeExportOwner, options nativeExportCaptureOptions, captures []adoption.BoundIndexedDBCaptureResult) error {
	if len(captures) == 0 {
		return nil
	}
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if owner.closed || len(owner.phaseReceipts) != 1 || owner.phaseReceipts[0].Operation != "prepare" || !owner.phaseReceipts[0].OriginalJoined {
		return errors.New("native export initializer original owner not retired")
	}
	for _, executor := range owner.executors {
		if e := executor.Close(ctx); e != nil {
			return e
		}
	}
	root := owner.root
	parent := filepath.Join(root, "home", "Library", "WebKit", owner.request.BundleIdentifier, "WebsiteDataStore", owner.request.StoreUUID)
	origins := filepath.Join(parent, "Origins")
	if e := nativeExportOwnedDirectory(parent); e != nil {
		return e
	}
	if e := nativeExportOwnedDirectory(origins); e != nil {
		return e
	}
	salt, e := nativeExportReadSource(ctx, filepath.Join(options.Origins, "salt"), 65536)
	if e != nil {
		return e
	}
	origin, e := nativeExportReadSource(ctx, filepath.Join(options.Origins, options.TopDirectory, options.ClientDirectory, "origin"), 65536)
	if e != nil {
		return e
	}
	for _, captured := range captures {
		if !captured.OriginBindingVerified || captured.SourceOrigin != "tauri://localhost" || nativeExportDigest(salt) != captured.SaltSHA256 || nativeExportDigest(origin) != captured.OriginMetadataSHA256 {
			return errors.New("native export source origin binding changed")
		}
	}
	// The fresh native initializer may have created only salt/origin metadata.
	// Preserve all of it; refuse actual data rather than overwriting any history.
	if e = filepath.WalkDir(origins, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, e := os.Lstat(path)
		if e != nil {
			return e
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != uint32(os.Getuid()) || entry.Type()&os.ModeSymlink != 0 {
			return errors.New("native export fresh target metadata unsafe")
		}
		if info.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return errors.New("native export fresh target metadata unsafe")
		}
		relative, e := filepath.Rel(origins, path)
		if e != nil {
			return e
		}
		parts := strings.Split(relative, string(os.PathSeparator))
		if relative != "salt" && (len(parts) != 3 || parts[2] != "origin") {
			return errors.New("native export target contains data before install")
		}
		return nil
	}); e != nil {
		return e
	}
	stage := filepath.Join(root, "captured-origin-stage")
	if e = os.Mkdir(stage, 0700); e != nil {
		return e
	}
	destination := filepath.Join(stage, options.TopDirectory, options.ClientDirectory)
	if e = os.MkdirAll(destination, 0700); e != nil {
		return e
	}
	if e = nativeExportWriteExclusive(filepath.Join(stage, "salt"), salt, 0600); e != nil {
		return e
	}
	if e = nativeExportWriteExclusive(filepath.Join(destination, "origin"), origin, 0600); e != nil {
		return e
	}
	for _, captured := range captures {
		if !nativeExportInside(captured.Capture.Directory, filepath.Join(root, "captures")) {
			return errors.New("native export capture escaped own workspace")
		}
		target := filepath.Join(destination, "IndexedDB", captured.DatabaseRelative)
		if !nativeExportInside(target, filepath.Join(destination, "IndexedDB")) {
			return errors.New("native export database path escaped owned stage")
		}
		if e = os.MkdirAll(target, 0700); e != nil {
			return e
		}
		expected := map[string]bool{"IndexedDB.sqlite3": true}
		for _, name := range captured.Capture.BlobFiles {
			if !nativeExportBlobName.MatchString(name) {
				return errors.New("native export capture blob name invalid")
			}
			expected[name] = true
		}
		entries, e := os.ReadDir(captured.Capture.Directory)
		if e != nil {
			return e
		}
		seen := map[string]bool{}
		for _, entry := range entries {
			name := entry.Name()
			if name == "capture-result.json" || name == "origin-binding.json" {
				continue
			}
			if !expected[name] || seen[name] || entry.IsDir() {
				return errors.New("native export capture payload surface changed")
			}
			seen[name] = true
			expectedSHA := ""
			if name == "IndexedDB.sqlite3" {
				expectedSHA = captured.Capture.PrivateBackupSHA256
			}
			if e = nativeExportCloneChecked(ctx, filepath.Join(captured.Capture.Directory, name), filepath.Join(target, name), expectedSHA); e != nil {
				return e
			}
		}
		if len(seen) != len(expected) {
			return errors.New("native export capture payload incomplete")
		}
	}
	// Exclusive renames preserve a raced target rather than replacing even an
	// empty directory. No source/default website tree is ever renamed/deleted.
	if e = nativeExportRenameExclusive(origins, filepath.Join(root, "empty-initializer-Origins")); e != nil {
		return e
	}
	return nativeExportRenameExclusive(stage, origins)
}
