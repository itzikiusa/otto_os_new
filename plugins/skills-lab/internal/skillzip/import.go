// Package skillzip stages ordinary library ZIP uploads in a host-owned exchange directory.
package skillzip

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxArchiveBytes  = 2 * 1024 * 1024
	maxExpandedBytes = 16 * 1024 * 1024
	maxMembers       = 4096
	maxMemberName    = 1024
	maxMemberDepth   = 32
)

var errNative = errors.New("skill ZIP requires native processing")

// Result describes a complete private package. The host owns publication.
type Result struct {
	Name          string `json:"name"`
	ArchiveSHA256 string `json:"archive_sha256"`
	Files         int    `json:"files"`
	ExpandedBytes int64  `json:"expanded_bytes"`
}

// Extract reads archive.zip and writes to an empty package/ below stage. Any
// error leaves the host responsible for discarding that stage before fallback.
func Extract(ctx context.Context, stage, archiveDigest, nameOverride string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if !filepath.IsAbs(stage) || len(archiveDigest) != sha256.Size*2 {
		return Result{}, errNative
	}
	stageInfo, err := os.Lstat(stage)
	if err != nil || !stageInfo.IsDir() || stageInfo.Mode().Perm() != 0o700 {
		return Result{}, errNative
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		return Result{}, err
	}
	defer root.Close()
	folder, err := root.Lstat("package")
	if err != nil || !folder.IsDir() {
		return Result{}, errNative
	}
	packageRoot, err := root.OpenRoot("package")
	if err != nil {
		return Result{}, err
	}
	defer packageRoot.Close()
	if err := requireEmpty(packageRoot); err != nil {
		return Result{}, err
	}
	archive, err := checkedArchive(ctx, root, archiveDigest)
	if err != nil {
		return Result{}, err
	}
	defer archive.Close()
	info, err := archive.Stat()
	if err != nil {
		return Result{}, err
	}
	reader, err := zip.NewReader(archive, info.Size())
	if err != nil {
		return Result{}, err
	}
	if len(reader.File) == 0 || len(reader.File) > maxMembers || !singleDiskArchive(archive, info.Size(), reader) {
		return Result{}, errNative
	}
	prefix, err := packagePrefix(reader.File)
	if err != nil {
		return Result{}, err
	}
	name := nameOverride
	if name == "" && prefix != "" {
		name = path.Base(prefix)
	}
	if !safeSegment(name, false) {
		return Result{}, errNative
	}
	result := Result{Name: name, ArchiveSHA256: archiveDigest}
	strip := prefix
	if strip != "" {
		strip += "/"
	}
	buffer := make([]byte, 32*1024)
	for _, entry := range reader.File {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		name, within := strings.CutPrefix(entry.Name, strip)
		if !within || entry.FileInfo().IsDir() {
			continue
		}
		size, err := copyMember(ctx, packageRoot, entry, name, maxExpandedBytes-result.ExpandedBytes, buffer)
		if err != nil {
			return Result{}, err
		}
		result.Files++
		result.ExpandedBytes += size
	}
	return result, nil
}

func requireEmpty(root *os.Root) error {
	folder, err := root.Open(".")
	if err != nil {
		return err
	}
	defer folder.Close()
	entries, err := folder.ReadDir(1)
	if !errors.Is(err, io.EOF) || len(entries) != 0 {
		return errNative
	}
	return nil
}

func checkedArchive(ctx context.Context, root *os.Root, wantDigest string) (*os.File, error) {
	info, err := root.Lstat("archive.zip")
	if err != nil || !info.Mode().IsRegular() || info.Size() < 4 || info.Size() > maxArchiveBytes {
		return nil, errNative
	}
	file, err := root.Open("archive.zip")
	if err != nil {
		return nil, err
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		_ = file.Close()
		return nil, errNative
	}
	var signature [4]byte
	if _, err := file.ReadAt(signature[:], 0); err != nil || signature != [4]byte{'P', 'K', 3, 4} {
		_ = file.Close()
		return nil, errNative
	}
	hash := sha256.New()
	read, err := io.Copy(hash, io.LimitReader(contextReader{ctx, file}, maxArchiveBytes+1))
	if err != nil || read != info.Size() || hex.EncodeToString(hash.Sum(nil)) != wantDigest {
		_ = file.Close()
		return nil, errNative
	}
	return file, nil
}

func singleDiskArchive(file *os.File, size int64, archive *zip.Reader) bool {
	// Reject alternate base offsets, trailing bytes and multipart archives.
	// archive/zip is permissive about the disk fields; Rust rejects multipart.
	const endRecordSize = 22
	var record [endRecordSize]byte
	end := size - endRecordSize - int64(len(archive.Comment))
	if end < 0 {
		return false
	}
	if _, err := file.ReadAt(record[:], end); err != nil || string(record[:4]) != "PK\x05\x06" {
		return false
	}
	disk := binary.LittleEndian.Uint32(record[4:8])
	diskRecords := binary.LittleEndian.Uint16(record[8:10])
	totalRecords := binary.LittleEndian.Uint16(record[10:12])
	directorySize := binary.LittleEndian.Uint32(record[12:16])
	directoryOffset := binary.LittleEndian.Uint32(record[16:20])
	commentSize := binary.LittleEndian.Uint16(record[20:22])
	if disk != 0 || diskRecords != totalRecords || int(totalRecords) != len(archive.File) ||
		int64(directoryOffset)+int64(directorySize) != end || int(commentSize) != len(archive.Comment) {
		return false
	}
	// The native reader opens every local header during package discovery,
	// including entries outside the selected wrapper.
	type dataRange struct{ start, end int64 }
	members := make([]dataRange, 0, len(archive.File))
	for _, entry := range archive.File {
		start, err := entry.DataOffset()
		if err != nil || start < 0 || start > int64(directoryOffset) ||
			entry.CompressedSize64 > uint64(int64(directoryOffset)-start) {
			return false
		}
		members = append(members, dataRange{start, start + int64(entry.CompressedSize64)})
	}
	slices.SortFunc(members, func(a, b dataRange) int { return int(a.start - b.start) })
	for i := 1; i < len(members); i++ {
		if members[i-1].end > members[i].start || members[i-1].start == members[i].start {
			return false
		}
	}
	return true
}

func ordinaryExtra(field []byte) bool {
	// The old reader can take names from some extra fields. Accept the plain
	// layout and the ordinary single modification timestamp only.
	return len(field) == 0 || len(field) == 9 && field[0] == 0x55 && field[1] == 0x54 &&
		field[2] == 5 && field[3] == 0 && field[4] == 1
}

func safeSegment(segment string, allowDot bool) bool {
	if segment == "" || segment == "." || segment == ".." {
		return false
	}
	for _, char := range segment {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' ||
			char == '-' || char == '_' || allowDot && char == '.' {
			continue
		}
		return false
	}
	return true
}

type memberPath struct {
	original string
	isDir    bool
}

// packagePrefix validates structural metadata before writing any entry. A
// shape needing compatibility interpretation goes back to the native reader.
func packagePrefix(files []*zip.File) (string, error) {
	const allowedFlags = (1 << 3) | (1 << 11) // stream descriptor and UTF-8
	seen := make(map[string]bool, len(files))
	tree := make(map[string]memberPath, len(files))
	prefix, bestDepth := "", maxMemberName+1
	ambiguous := false
	for _, file := range files {
		mode := file.Mode()
		isDir := mode.IsDir()
		if len(file.Name) > maxMemberName || file.Flags & ^uint16(allowedFlags) != 0 ||
			file.Method != zip.Store && file.Method != zip.Deflate ||
			(!mode.IsRegular() && !isDir) || isDir != strings.HasSuffix(file.Name, "/") || !ordinaryExtra(file.Extra) ||
			isDir && file.UncompressedSize64 != 0 {
			return "", errNative
		}
		name := strings.TrimSuffix(file.Name, "/")
		folded := strings.ToLower(name)
		if seen[folded] || !registerPath(tree, name, isDir) {
			return "", errNative
		}
		seen[folded] = true
		if !isDir && path.Base(name) == "SKILL.md" {
			depth := strings.Count(name, "/")
			if depth == bestDepth {
				ambiguous = true
			} else if depth < bestDepth {
				prefix, bestDepth, ambiguous = path.Dir(name), depth, false
			}
		}
	}
	if bestDepth > maxMemberName || ambiguous {
		return "", errNative
	}
	if prefix == "." {
		prefix = ""
	}
	return prefix, nil
}

func registerPath(tree map[string]memberPath, name string, directory bool) bool {
	components := strings.Split(name, "/")
	if len(components) > maxMemberDepth {
		return false
	}
	end := 0
	for i, component := range components {
		if !safeSegment(component, true) {
			return false
		}
		end += len(component)
		current := name[:end]
		entry := memberPath{current, directory || i != len(components)-1}
		key := strings.ToLower(current)
		if existing, ok := tree[key]; ok && existing != entry {
			return false
		}
		tree[key] = entry
		end++
	}
	return true
}

func copyMember(ctx context.Context, root *os.Root, member *zip.File, name string, remaining int64, buffer []byte) (int64, error) {
	if member.UncompressedSize64 > uint64(remaining) {
		return 0, errNative
	}
	in, err := member.Open()
	if err != nil {
		return 0, err
	}
	defer in.Close()
	if folder := path.Dir(name); folder != "." {
		if err := root.MkdirAll(folder, 0o777); err != nil {
			return 0, err
		}
	}
	out, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.CopyBuffer(out, io.LimitReader(contextReader{ctx, in}, remaining+1), buffer)
	if copyErr == nil && n <= remaining && path.Ext(name) == ".sh" && path.Base(name) != ".sh" {
		// Match the native best-effort executable bit for shell scripts.
		_ = out.Chmod(0o755)
	}
	closeErr := out.Close()
	if copyErr != nil {
		return 0, copyErr
	}
	if n > remaining {
		return 0, errNative
	}
	return n, closeErr
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (reader contextReader) Read(dst []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	return reader.Reader.Read(dst)
}
