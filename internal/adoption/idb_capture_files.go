package adoption

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func idbCaptureCanonical(path string, directory bool) error {
	if !filepath.IsAbs(path) {
		return idbCaptureFailure("absolute_owned_path_required")
	}
	resolved, e := filepath.EvalSymlinks(path)
	if e != nil || resolved != path {
		return idbCaptureFailure("canonical_owned_path_required")
	}
	info, e := os.Lstat(path)
	if e != nil {
		return e
	}
	identity, e := idbCaptureStat(info)
	if e != nil {
		return e
	}
	if identity.UID != uint32(os.Getuid()) || info.IsDir() != directory {
		return idbCaptureFailure("owned_path_required")
	}
	return nil
}
func idbCaptureInside(child, parent string) bool {
	relative, e := filepath.Rel(parent, child)
	return e == nil && (relative == "." || relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)))
}
func idbCaptureRead(ctx context.Context, path string) (idbCaptureFile, error) {
	var result idbCaptureFile
	if e := ctx.Err(); e != nil {
		return result, e
	}
	f, e := idbCaptureOpenRead(path)
	if e != nil {
		return result, e
	}
	defer f.Close()
	before, e := f.Stat()
	if e != nil {
		return result, e
	}
	identity, e := idbCaptureStat(before)
	if e != nil {
		return result, e
	}
	if !before.Mode().IsRegular() || identity.UID != uint32(os.Getuid()) {
		return result, idbCaptureFailure("regular_owned_file_required")
	}
	hash := sha256.New()
	buffer := make([]byte, 64*1024)
	for {
		if e = ctx.Err(); e != nil {
			return result, e
		}
		n, readErr := f.Read(buffer)
		if n > 0 {
			_, _ = hash.Write(buffer[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return result, readErr
		}
	}
	after, e := f.Stat()
	if e != nil {
		return result, e
	}
	named, e := os.Lstat(path)
	if e != nil {
		return result, e
	}
	a, e := idbCaptureStat(after)
	if e != nil {
		return result, e
	}
	b, e := idbCaptureStat(named)
	if e != nil {
		return result, e
	}
	if identity != a || a != b {
		return result, idbCaptureChanged
	}
	return idbCaptureFile{a, hex.EncodeToString(hash.Sum(nil))}, nil
}
func idbCaptureInventory(ctx context.Context, directory string) (idbCaptureScan, error) {
	var result idbCaptureScan
	before, e := os.Lstat(directory)
	if e != nil {
		return result, e
	}
	identity, e := idbCaptureStat(before)
	if e != nil {
		return result, e
	}
	if !before.IsDir() || identity.UID != uint32(os.Getuid()) {
		return result, idbCaptureFailure("source_directory_required")
	}
	entries, e := os.ReadDir(directory)
	if e != nil {
		return result, e
	}
	result = idbCaptureScan{identity.Device, identity.Inode, map[string]idbCaptureFile{}}
	for _, entry := range entries {
		if e = ctx.Err(); e != nil {
			return result, e
		}
		name := entry.Name()
		path := filepath.Join(directory, name)
		if name == idbCaptureMain+"-shm" {
			info, e := os.Lstat(path)
			if e != nil {
				return result, e
			}
			s, e := idbCaptureStat(info)
			if e != nil {
				return result, e
			}
			if !info.Mode().IsRegular() || s.UID != uint32(os.Getuid()) {
				return result, idbCaptureFailure("unsafe_volatile_shm")
			}
			continue
		}
		if name != idbCaptureMain && name != idbCaptureMain+"-wal" && !idbCaptureBlob.MatchString(name) {
			return result, idbCaptureFailure("unknown_store_surface")
		}
		value, e := idbCaptureRead(ctx, path)
		if e != nil {
			return result, e
		}
		result.Files[name] = value
	}
	if _, ok := result.Files[idbCaptureMain]; !ok {
		return result, idbCaptureFailure("main_database_missing")
	}
	after, e := os.Lstat(directory)
	if e != nil {
		return result, e
	}
	last, e := idbCaptureStat(after)
	if e != nil {
		return result, e
	}
	if result.Device != last.Device || result.Inode != last.Inode {
		return result, idbCaptureChanged
	}
	return result, nil
}
func idbCaptureEqual(a, b idbCaptureScan) bool {
	if a.Device != b.Device || a.Inode != b.Inode || len(a.Files) != len(b.Files) {
		return false
	}
	for name, value := range a.Files {
		if b.Files[name] != value {
			return false
		}
	}
	return true
}
