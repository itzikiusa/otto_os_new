// Package archivefs supplies descriptor-relative snapshot I/O. Every parent and
// leaf lookup is anchored; no existing destination is opened for writing.
package archivefs

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"otto/internal/core"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const MaxFileBytes = 64 * 1024 * 1024
const MaxArchiveBytes = 256 * 1024 * 1024
const MaxEntries = 100000
const DesignBlobsDir = "design/blobs"
const DesignBlobsRootID = "data-design/blobs"

var dataRoots = []string{"library", "canvas", "product", "snips", "transcripts", "workflow-context", "scheduled", "personal", "insights"}

func DataRoots() []string { return append([]string{}, dataRoots...) }

type Root struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"`
	OwnerID *string `json:"owner_id,omitempty"`
}
type File struct {
	Root          string `json:"root"`
	Path          string `json:"path"`
	SHA256        string `json:"sha256"`
	ContentBase64 string `json:"content_base64"`
}

func invalid(s string) error  { return core.Error{Kind: core.Invalid, Detail: s} }
func conflict(s string) error { return core.Error{Kind: core.Conflict, Detail: s} }
func asset(e error) error {
	if e == nil {
		return nil
	}
	return invalid("Archive asset: " + e.Error())
}
func internal(e error) error {
	if e == nil {
		return nil
	}
	return core.Error{Kind: core.Internal, Detail: e.Error()}
}
func Digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func Relative(path string) ([]string, error) {
	if path == "" || strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\\\x00") {
		return nil, invalid("Invalid archive file path")
	}
	parts := strings.Split(path, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return nil, invalid("Archive paths cannot contain empty, dot or parent components")
		}
	}
	return parts, nil
}
func dirFlags() int { return unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC }
func parent(root, path string, create bool) (int, string, error) {
	parts, e := Relative(path)
	if e != nil {
		return -1, "", e
	}
	fd, e := unix.Open(root, dirFlags(), 0)
	if e != nil {
		return -1, "", asset(e)
	}
	for _, p := range parts[:len(parts)-1] {
		next, e := unix.Openat(fd, p, dirFlags(), 0)
		if errors.Is(e, unix.ENOENT) && create {
			e = unix.Mkdirat(fd, p, 0700)
			if e == nil || errors.Is(e, unix.EEXIST) {
				next, e = unix.Openat(fd, p, dirFlags(), 0)
			}
		}
		unix.Close(fd)
		if e != nil {
			if errors.Is(e, unix.ENOENT) && !create {
				return -1, "", nil
			}
			return -1, "", asset(e)
		}
		fd = next
	}
	return fd, parts[len(parts)-1], nil
}
func Exists(root, path string) (bool, error) {
	fd, leaf, e := parent(root, path, false)
	if e != nil {
		return false, e
	}
	if fd < 0 {
		return false, nil
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	e = unix.Fstatat(fd, leaf, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(e, unix.ENOENT) {
		return false, nil
	}
	if e != nil {
		return false, asset(e)
	}
	if st.Mode&unix.S_IFMT == unix.S_IFLNK {
		return false, invalid("Restore destination contains a symlink")
	}
	return true, nil
}
func Publish(root, path string, b []byte) (bool, error) {
	return PublishUsing(root, path, func(f *os.File) error {
		if _, e := f.Write(b); e != nil {
			return e
		}
		return f.Sync()
	})
}
func PublishUsing(root, path string, write func(*os.File) error) (bool, error) {
	fd, leaf, e := parent(root, path, true)
	if e != nil {
		return false, e
	}
	defer unix.Close(fd)
	opened, e := unix.Openat(fd, leaf, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if errors.Is(e, unix.EEXIST) {
		return false, nil
	}
	if e != nil {
		return false, asset(e)
	}
	f := os.NewFile(uintptr(opened), leaf)
	defer f.Close()
	if e = write(f); e != nil {
		var owned, current unix.Stat_t
		if unix.Fstat(opened, &owned) == nil && unix.Fstatat(fd, leaf, &current, unix.AT_SYMLINK_NOFOLLOW) == nil && owned.Ino == current.Ino && owned.Dev == current.Dev {
			_ = unix.Unlinkat(fd, leaf, 0)
		}
		return false, asset(e)
	}
	return true, nil
}
func RemoveMatching(root, path, hash string) error {
	fd, leaf, e := parent(root, path, false)
	if e != nil {
		return e
	}
	if fd < 0 {
		return asset(unix.ENOENT)
	}
	defer unix.Close(fd)
	opened, e := unix.Openat(fd, leaf, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if e != nil {
		return asset(e)
	}
	f := os.NewFile(uintptr(opened), leaf)
	defer f.Close()
	var owned, current unix.Stat_t
	if e = unix.Fstat(opened, &owned); e != nil {
		return asset(e)
	}
	b, e := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if e != nil {
		return asset(e)
	}
	if e = unix.Fstatat(fd, leaf, &current, unix.AT_SYMLINK_NOFOLLOW); e != nil {
		return asset(e)
	}
	if Digest(b) == hash && owned.Ino == current.Ino && owned.Dev == current.Dev {
		return asset(unix.Unlinkat(fd, leaf, 0))
	}
	return nil
}
func readAt(fd int, name string) ([]byte, error) {
	opened, e := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(e, unix.ENOENT) {
		return nil, nil
	}
	if e != nil {
		return nil, conflict("Snapshot file is inaccessible or a symlink")
	}
	f := os.NewFile(uintptr(opened), name)
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return nil, internal(e)
	}
	if !st.Mode().IsRegular() {
		return nil, invalid("Snapshot entries must be regular files")
	}
	if st.Size() < 0 || st.Size() > MaxFileBytes {
		return nil, invalid("Snapshot file exceeds 64 MiB")
	}
	b, e := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if e != nil {
		return nil, internal(e)
	}
	if len(b) > MaxFileBytes {
		return nil, invalid("Snapshot file exceeds 64 MiB")
	}
	return b, nil
}
func Read(root, path string) ([]byte, error) {
	fd, leaf, e := gitParent(root, path, false)
	if e != nil {
		return nil, e
	}
	if fd < 0 {
		return nil, nil
	}
	defer unix.Close(fd)
	return readAt(fd, leaf)
}
func verify(fd int, leaf string, expected *string) error {
	b, e := readAt(fd, leaf)
	if e != nil {
		return e
	}
	if expected == nil && b == nil {
		return nil
	}
	if expected != nil && b != nil && Digest(b) == *expected {
		return nil
	}
	return conflict("Snapshot file changed since preview; export stopped")
}
func GitPublish(root, path string, b []byte, expected *string) error {
	if len(b) > MaxFileBytes {
		return invalid("Snapshot file exceeds 64 MiB")
	}
	fd, leaf, e := gitParent(root, path, true)
	if e != nil {
		return e
	}
	defer unix.Close(fd)
	temp := ".otto-export-" + core.NewID()
	opened, e := unix.Openat(fd, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if e != nil {
		return internal(e)
	}
	defer unix.Unlinkat(fd, temp, 0)
	f := os.NewFile(uintptr(opened), temp)
	defer f.Close()
	if _, e = f.Write(b); e != nil {
		return internal(e)
	}
	if e = f.Sync(); e != nil {
		return internal(e)
	}
	if e = verify(fd, leaf, expected); e != nil {
		return e
	}
	if expected == nil {
		if e = unix.Linkat(fd, temp, fd, leaf, 0); e != nil {
			return conflict("Snapshot destination appeared during export")
		}
		return nil
	}
	return internal(unix.Renameat(fd, temp, fd, leaf))
}
func GitRemove(root, path, expected string) error {
	fd, leaf, e := gitParent(root, path, false)
	if e != nil {
		return e
	}
	if fd < 0 {
		return conflict("Snapshot file disappeared during export")
	}
	defer unix.Close(fd)
	if e = verify(fd, leaf, &expected); e != nil {
		return e
	}
	return internal(unix.Unlinkat(fd, leaf, 0))
}
// RenameChildrenNoReplace moves one child between direct subdirectories of
// root. The directory descriptors prevent symlink traversal, and even an
// empty existing target is preserved.
func RenameChildrenNoReplace(root *os.File, sourceDir, name, destinationDir, target string) error {
	for _, part := range []string{sourceDir, name, destinationDir, target} {
		parts, err := Relative(part)
		if err != nil || len(parts) != 1 {
			return invalid("exclusive rename requires individual child names")
		}
	}
	defer runtime.KeepAlive(root)
	rootFD := int(root.Fd())
	source, err := unix.Openat(rootFD, sourceDir, dirFlags(), 0)
	if err != nil {
		return err
	}
	defer unix.Close(source)
	destination, err := unix.Openat(rootFD, destinationDir, dirFlags(), 0)
	if err != nil {
		return err
	}
	defer unix.Close(destination)
	return renameNoReplace(source, name, destination, target)
}

func PublishRenamed(root, stage, name, path string) (supported, wrote bool, err error) {
	fd, leaf, e := parent(root, path, true)
	if e != nil {
		return false, false, e
	}
	defer unix.Close(fd)
	sfd, e := unix.Open(stage, dirFlags(), 0)
	if e != nil {
		return false, false, invalid(e.Error())
	}
	defer unix.Close(sfd)
	e = renameNoReplace(sfd, name, fd, leaf)
	if e == nil {
		return true, true, nil
	}
	if errors.Is(e, unix.EEXIST) {
		return true, false, nil
	}
	if errors.Is(e, unix.EINVAL) || errors.Is(e, unix.ENOTSUP) || errors.Is(e, unix.ENOSYS) || errors.Is(e, unix.EXDEV) {
		return false, false, nil
	}
	return false, false, invalid(e.Error())
}
func excludedName(name string) bool {
	name = asciiLower(name)
	switch name {
	case ".otto-sync", ".git", ".env", "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa", "credentials", "credentials.json", "secrets.json", "secrets.yaml", "secrets.yml":
		return true
	}
	if strings.HasPrefix(name, ".env.") {
		return true
	}
	switch filepath.Ext(name) {
	case ".pem", ".key", ".p12", ".pfx":
		return true
	}
	return false
}
func IsBlobName(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
func RootRelative(root Root, restoreID string) (string, error) {
	switch root.Kind {
	case "data":
		if root.OwnerID == nil {
			return "", invalid("Missing data root name")
		}
		dir := *root.OwnerID
		known := dir == DesignBlobsDir
		for _, v := range dataRoots {
			known = known || v == dir
		}
		if !known || root.ID != "data-"+dir {
			return "", invalid("Unknown managed asset root")
		}
		return dir, nil
	case "vault":
		if root.OwnerID == nil {
			return "", invalid("Missing vault root id")
		}
		id := *root.OwnerID
		if _, e := strconv.ParseInt(id, 10, 64); e != nil || root.ID != "vault-"+id {
			return "", invalid("Invalid vault root")
		}
		return "restored/" + restoreID + "/vaults/" + id, nil
	}
	return "", invalid("Unknown archive asset root kind")
}
func DecodeBase64(s string) ([]byte, error) {
	if strings.ContainsAny(s, "\r\n") {
		return nil, errors.New("invalid base64")
	}
	return base64.StdEncoding.Strict().DecodeString(s)
}
func ValidateFiles(roots []Root, files []File) error {
	rootMap := map[string]bool{}
	for _, r := range roots {
		rootMap[r.ID] = true
	}
	if len(rootMap) != len(roots) {
		return invalid("Duplicate archive roots")
	}
	for _, r := range roots {
		if _, e := RootRelative(r, "preview"); e != nil {
			return e
		}
	}
	paths := map[string]bool{}
	total := 0
	for _, f := range files {
		if !rootMap[f.Root] {
			return invalid("File refers to an unknown archive root")
		}
		parts, e := Relative(f.Path)
		if e != nil {
			return e
		}
		for _, p := range parts {
			if excludedName(p) {
				return invalid("Credential files and Git metadata cannot be imported")
			}
		}
		if f.Root == DesignBlobsRootID && (!IsBlobName(f.Path) || f.Path != f.SHA256) {
			return invalid("A design blob must be named by its sha256")
		}
		key := f.Root + "\x00" + f.Path
		if paths[key] {
			return invalid("Duplicate archive file")
		}
		paths[key] = true
		if len(f.ContentBase64) > ((MaxFileBytes+2)/3)*4 {
			return invalid("Archive file exceeds 64 MiB")
		}
		total += len(f.ContentBase64)
		if total > MaxArchiveBytes {
			return invalid("Archive exceeds 256 MiB")
		}
		b, e := DecodeBase64(f.ContentBase64)
		if e != nil {
			return invalid("Invalid archive file encoding")
		}
		if len(b) > MaxFileBytes || Digest(b) != f.SHA256 {
			return invalid("Archive asset hash/size validation failed")
		}
	}
	return nil
}
func SourceFiles(root Root, path string, out *[]File, excluded *[]string, total *int) error {
	fd, e := unix.Open(path, dirFlags(), 0)
	if e != nil {
		return asset(e)
	}
	defer unix.Close(fd)
	return walk(root, fd, "", out, excluded, total)
}
func walk(root Root, fd int, prefix string, out *[]File, excluded *[]string, total *int) error {
	dup, e := unix.Dup(fd)
	if e != nil {
		return asset(e)
	}
	dir := os.NewFile(uintptr(dup), "archive-dir")
	names, e := dir.Readdirnames(-1)
	dir.Close()
	if e != nil {
		return asset(e)
	}
	sort.Strings(names)
	for _, name := range names {
		if !utf8.ValidString(name) {
			return asset(errors.New("non-UTF-8 file name"))
		}
		path := name
		if prefix != "" {
			path = prefix + "/" + name
		}
		if name == ".otto-sync" {
			continue
		}
		if excludedName(name) {
			*excluded = append(*excluded, fmt.Sprintf("file %s/%s: credentials or repository metadata", root.ID, path))
			continue
		}
		var st unix.Stat_t
		if e = unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); e != nil {
			return asset(e)
		}
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFDIR:
			child, e := unix.Openat(fd, name, dirFlags(), 0)
			if e != nil {
				return asset(e)
			}
			e = walk(root, child, path, out, excluded, total)
			unix.Close(child)
			if e != nil {
				return e
			}
		case unix.S_IFREG:
			if st.Size < 0 || st.Size > MaxFileBytes {
				return invalid(fmt.Sprintf("Asset %s/%s exceeds 64 MiB; archive not exported", root.ID, path))
			}
			opened, e := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
			if e != nil {
				return asset(e)
			}
			f := os.NewFile(uintptr(opened), name)
			before, e := f.Stat()
			if e != nil {
				f.Close()
				return asset(e)
			}
			if !before.Mode().IsRegular() {
				f.Close()
				return invalid("Asset changed to a non-regular file")
			}
			b, e := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
			if e != nil {
				f.Close()
				return asset(e)
			}
			after, e := f.Stat()
			f.Close()
			if e != nil {
				return asset(e)
			}
			if before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
				return invalid("Asset changed during export; retry after saving")
			}
			if len(b) > MaxFileBytes {
				return invalid("Asset grew beyond the 64 MiB limit")
			}
			*total += ((len(b) + 2) / 3) * 4
			if *total > MaxArchiveBytes {
				return invalid("Archive exceeds 256 MiB; no partial archive is returned")
			}
			*out = append(*out, File{root.ID, path, Digest(b), base64.StdEncoding.EncodeToString(b)})
		default:
			return invalid(fmt.Sprintf("Asset %s/%s is a symlink or special file; complete export requires regular files", root.ID, path))
		}
	}
	return nil
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func gitParent(root, path string, create bool) (int, string, error) {
	parts, e := Relative(path)
	if e != nil {
		return -1, "", e
	}
	fd, e := unix.Open(root, dirFlags(), 0)
	if e != nil {
		return -1, "", internal(e)
	}
	for _, p := range parts[:len(parts)-1] {
		next, e := unix.Openat(fd, p, dirFlags(), 0)
		if errors.Is(e, unix.ENOENT) && create {
			e = unix.Mkdirat(fd, p, 0700)
			if e != nil && !errors.Is(e, unix.EEXIST) {
				unix.Close(fd)
				return -1, "", internal(e)
			}
			next, e = unix.Openat(fd, p, dirFlags(), 0)
			if e != nil {
				unix.Close(fd)
				return -1, "", conflict("Snapshot parent changed or is a symlink")
			}
		}
		unix.Close(fd)
		if e != nil {
			if errors.Is(e, unix.ENOENT) && !create {
				return -1, "", nil
			}
			return -1, "", conflict("Snapshot parent must be a directory without symlinks")
		}
		fd = next
	}
	return fd, parts[len(parts)-1], nil
}
