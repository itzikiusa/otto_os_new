package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

type nativeExportRequest struct {
	Version             int    `json:"version"`
	Operation           string `json:"operation"`
	Root                string `json:"root"`
	Nonce               string `json:"nonce"`
	BundleIdentifier    string `json:"bundle_identifier"`
	StoreUUID           string `json:"store_uuid"`
	ExecutableSHA256    string `json:"executable_sha256"`
	AssetManifestSHA256 string `json:"asset_manifest_sha256"`
}

var nativeExportUUID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)
var nativeExportSHA = regexp.MustCompile(`^[a-f0-9]{64}$`)

func nativeExportPrivateInfo(path string, directory bool) (os.FileInfo, error) {
	info, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	owned, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owned.Uid != uint32(os.Getuid()) || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("native export owned path required")
	}
	if directory {
		if !info.IsDir() || info.Mode().Perm() != 0700 {
			return nil, errors.New("native export private directory required")
		}
	} else if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, errors.New("native export private regular file required")
	}
	return info, nil
}
func nativeExportReadPrivate(ctx context.Context, path string, max int64) ([]byte, error) {
	if ctx == nil {
		return nil, errors.New("native export lifetime required")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	before, e := nativeExportPrivateInfo(path, false)
	if e != nil {
		return nil, e
	}
	if before.Size() < 0 || before.Size() > max {
		return nil, errors.New("native export metadata size unqualified")
	}
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	opened, e := f.Stat()
	if e != nil || !os.SameFile(before, opened) {
		return nil, errors.New("native export selected file changed")
	}
	raw, e := io.ReadAll(io.LimitReader(f, max+1))
	if e != nil {
		return nil, e
	}
	if int64(len(raw)) > max {
		return nil, errors.New("native export metadata size unqualified")
	}
	after, e := f.Stat()
	if e != nil {
		return nil, e
	}
	named, e := nativeExportPrivateInfo(path, false)
	if e != nil {
		return nil, e
	}
	if !os.SameFile(opened, after) || !os.SameFile(after, named) || opened.Size() != after.Size() || after.Size() != named.Size() || !opened.ModTime().Equal(after.ModTime()) || !after.ModTime().Equal(named.ModTime()) || int64(len(raw)) != after.Size() {
		return nil, errors.New("native export selected file changed")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return raw, nil
}
func nativeExportDecode(raw []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if e := decoder.Decode(value); e != nil {
		return e
	}
	if e := decoder.Decode(new(any)); e != io.EOF {
		return errors.New("native export trailing JSON")
	}
	return nil
}
func loadNativeExportRequest(ctx context.Context, path string) (nativeExportRequest, error) {
	var request nativeExportRequest
	if ctx == nil {
		return request, errors.New("native export lifetime required")
	}
	if e := ctx.Err(); e != nil {
		return request, e
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return request, errors.New("native export explicit canonical request required")
	}
	raw, e := nativeExportReadPrivate(ctx, path, 65536)
	if e != nil {
		return request, e
	}
	if e = nativeExportDecode(raw, &request); e != nil {
		return request, e
	}
	if request.Version != 1 || (request.Operation != "prepare" && request.Operation != "export" && request.Operation != "cleanup") || !nativeExportUUID.MatchString(request.Nonce) || !nativeExportUUID.MatchString(request.StoreUUID) || request.Nonce == request.StoreUUID || request.BundleIdentifier != "com.otto.nativecontinuity."+request.Nonce || !nativeExportSHA.MatchString(request.ExecutableSHA256) || !nativeExportSHA.MatchString(request.AssetManifestSHA256) {
		return request, errors.New("native export selection metadata invalid")
	}
	if request.Root != filepath.Dir(path) || filepath.Base(path) != "request-"+request.Operation+".json" {
		return request, errors.New("native export request/root mismatch")
	}
	physical, e := filepath.EvalSymlinks(request.Root)
	if e != nil || physical != request.Root {
		return request, errors.New("native export root must be canonical")
	}
	if _, e = nativeExportPrivateInfo(request.Root, true); e != nil {
		return request, e
	}
	return request, nil
}
func parseNativeExportSelector(args []string) (bool, string, error) {
	selected := false
	for _, arg := range args {
		if arg == "--native-continuity-export" || strings.HasPrefix(arg, "--native-continuity-export=") {
			selected = true
		}
	}
	if !selected {
		return false, "", nil
	}
	var path string
	if len(args) == 2 && args[0] == "--native-continuity-export" {
		path = args[1]
	} else if len(args) == 1 && strings.HasPrefix(args[0], "--native-continuity-export=") {
		path = strings.TrimPrefix(args[0], "--native-continuity-export=")
	} else {
		return true, "", errors.New("native export selector must be exclusive with one request")
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return true, "", errors.New("native export selector requires an absolute canonical request")
	}
	return true, path, nil
}
func nativeExportDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
