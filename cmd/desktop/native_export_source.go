package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// Source reads are always readonly/nofollow. Public installed UI files need not
// have private capture-file modes; their selected manifest pins exact bytes.
func nativeExportReadSource(ctx context.Context, path string, max int64) ([]byte, error) {
	if ctx == nil {
		return nil, errors.New("native export source lifetime required")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	before, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if !before.Mode().IsRegular() || before.Size() < 0 || before.Size() > max {
		return nil, errors.New("native export regular bounded source required")
	}
	raw, e := io.ReadAll(io.LimitReader(&nativeExportContextReader{ctx: ctx, reader: f}, max+1))
	if e != nil {
		return nil, e
	}
	if int64(len(raw)) > max {
		return nil, errors.New("native export source too large")
	}
	after, e := f.Stat()
	if e != nil {
		return nil, e
	}
	named, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	if !os.SameFile(before, after) || !os.SameFile(after, named) || !named.Mode().IsRegular() || before.Size() != after.Size() || after.Size() != named.Size() || int64(len(raw)) != after.Size() || !before.ModTime().Equal(after.ModTime()) || !after.ModTime().Equal(named.ModTime()) {
		return nil, errors.New("native export source generation changed")
	}
	return raw, nil
}
func nativeExportCopySelectedAssets(ctx context.Context, source, root, manifestSHA string) error {
	if !filepath.IsAbs(source) {
		return errors.New("native export selected assets require absolute directory")
	}
	physical, e := filepath.EvalSymlinks(source)
	if e != nil || physical != source {
		return errors.New("native export selected assets require canonical directory")
	}
	raw, e := nativeExportReadSource(ctx, filepath.Join(source, "manifest.json"), 65536)
	if e != nil {
		return e
	}
	if nativeExportDigest(raw) != manifestSHA {
		return errors.New("native export source manifest changed")
	}
	manifest, e := nativeExportParseAssetManifest(raw)
	if e != nil {
		return e
	}
	for _, file := range manifest.Files {
		payload, e := nativeExportReadSource(ctx, filepath.Join(source, file.Path), file.Bytes)
		if e != nil {
			return e
		}
		if int64(len(payload)) != file.Bytes || nativeExportDigest(payload) != file.SHA256 {
			return errors.New("native export selected source asset changed")
		}
		if e = nativeExportWriteExclusive(filepath.Join(root, "assets", file.Path), payload, 0600); e != nil {
			return e
		}
	}
	if e = nativeExportWriteExclusive(filepath.Join(root, "assets", "manifest.json"), raw, 0600); e != nil {
		return e
	}
	again, e := nativeExportReadSource(ctx, filepath.Join(source, "manifest.json"), 65536)
	if e != nil || nativeExportDigest(again) != manifestSHA {
		return errors.New("native export source manifest changed during copy")
	}
	return nil
}
func nativeExportInside(child, parent string) bool {
	relative, e := filepath.Rel(parent, child)
	return e == nil && relative != ".." && !filepath.IsAbs(relative) && len(relative) > 0 && (len(relative) < 3 || relative[:3] != ".."+string(os.PathSeparator))
}
func nativeExportOwnedDirectory(path string) error {
	physical, e := filepath.EvalSymlinks(path)
	if e != nil || physical != path {
		return errors.New("native export source directory must be canonical")
	}
	info, e := os.Lstat(path)
	if e != nil {
		return e
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Getuid()) || !info.IsDir() {
		return errors.New("native export owned source directory required")
	}
	return nil
}
