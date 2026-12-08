package adoption

// Origin metadata is a small explicit producer format, not structured clone.
// This entry point accepts only the known first-party tauri origin; it never
// discovers a default store or opens an original database through SQLite.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type BoundIndexedDBCaptureRequest struct {
	Origins, TopDirectory, ClientDirectory, DatabaseRelative string
	Workspace, Store, ByteOrder                              string
	MaxAttempts                                              int
	Deadline                                                 time.Duration
}
type BoundIndexedDBCaptureResult struct {
	Version               int                    `json:"version"`
	Capture               IndexedDBCaptureResult `json:"capture"`
	OriginBindingVerified bool                   `json:"both_origin_tuples_and_directory_hashes_verified"`
	SourceOrigin          string                 `json:"source_origin_verified"`
	SaltSHA256            string                 `json:"salt_sha256"`
	OriginMetadataSHA256  string                 `json:"origin_metadata_sha256"`
	DatabaseRelative      string                 `json:"relative_database_path"`
}

var idbCaptureOriginDirectory = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

const idbCaptureSourceOrigin = "tauri://localhost"

func CaptureBoundIndexedDBStore(ctx context.Context, request BoundIndexedDBCaptureRequest) (BoundIndexedDBCaptureResult, error) {
	return newIndexedDBCapturer().captureBound(ctx, request)
}

// The opened FD is inspected before any read/hash. The small interface keeps
// this hard bound observable with a real FD read counter in unit controls.
type idbCaptureMetadataReader interface {
	io.Reader
	Stat() (os.FileInfo, error)
}

func idbCaptureSmallMetadata(ctx context.Context, path string) ([]byte, idbCaptureFile, error) {
	var empty idbCaptureFile
	if e := ctx.Err(); e != nil {
		return nil, empty, e
	}
	f, e := idbCaptureOpenRead(path)
	if e != nil {
		return nil, empty, e
	}
	raw, signature, readErr := idbCaptureReadSmallFD(ctx, path, f)
	closeErr := f.Close()
	return raw, signature, errors.Join(readErr, closeErr)
}
func idbCaptureReadSmallFD(ctx context.Context, path string, f idbCaptureMetadataReader) ([]byte, idbCaptureFile, error) {
	var empty idbCaptureFile
	if e := ctx.Err(); e != nil {
		return nil, empty, e
	}
	info, e := f.Stat()
	if e != nil {
		return nil, empty, e
	}
	before, e := idbCaptureStat(info)
	if e != nil {
		return nil, empty, e
	}
	if !info.Mode().IsRegular() || before.UID != uint32(os.Getuid()) {
		return nil, empty, idbCaptureFailure("regular_owned_metadata_required")
	}
	if before.Size < 0 || before.Size > 65536 {
		return nil, empty, idbCaptureFailure("origin_metadata_size_unqualified")
	}
	raw, e := io.ReadAll(io.LimitReader(f, 65537))
	if e != nil {
		return nil, empty, e
	}
	if len(raw) > 65536 {
		return nil, empty, idbCaptureFailure("origin_metadata_size_unqualified")
	}
	if e := ctx.Err(); e != nil {
		return nil, empty, e
	}
	afterInfo, e := f.Stat()
	if e != nil {
		return nil, empty, e
	}
	namedInfo, e := os.Lstat(path)
	if e != nil {
		return nil, empty, e
	}
	after, e := idbCaptureStat(afterInfo)
	if e != nil {
		return nil, empty, e
	}
	named, e := idbCaptureStat(namedInfo)
	if e != nil {
		return nil, empty, e
	}
	if before != after || after != named || int64(len(raw)) != before.Size {
		return nil, empty, idbCaptureChanged
	}
	sum := sha256.Sum256(raw)
	return raw, idbCaptureFile{Identity: before, SHA256: hex.EncodeToString(sum[:])}, nil
}

type idbOriginReader struct {
	raw    []byte
	offset int
	order  binary.ByteOrder
}

func (r *idbOriginReader) take(n uint64) ([]byte, error) {
	if n > uint64(len(r.raw)-r.offset) {
		return nil, idbCaptureFailure("origin_metadata_truncated")
	}
	start := r.offset
	r.offset += int(n)
	return r.raw[start:r.offset], nil
}
func (r *idbOriginReader) boolean() (bool, error) {
	v, e := r.take(1)
	if e != nil {
		return false, e
	}
	if v[0] > 1 {
		return false, idbCaptureFailure("origin_boolean_invalid")
	}
	return v[0] == 1, nil
}
func (r *idbOriginReader) asciiString() (string, error) {
	length, e := r.take(4)
	if e != nil {
		return "", e
	}
	n := r.order.Uint32(length)
	if n == 0xffffffff {
		return "", idbCaptureFailure("origin_null_string")
	}
	latin, e := r.boolean()
	if e != nil {
		return "", e
	}
	width := uint64(1)
	if !latin {
		width = 2
	}
	raw, e := r.take(uint64(n) * width)
	if e != nil {
		return "", e
	}
	// Both expected scheme/host are ASCII. Accept either producer string width,
	// while refusing unknown Unicode/invalid UTF16 instead of normalizing it.
	out := make([]byte, int(n))
	for i := range out {
		if latin {
			if raw[i] > 127 {
				return "", idbCaptureFailure("origin_not_known_first_party")
			}
			out[i] = raw[i]
		} else {
			v := r.order.Uint16(raw[2*i : 2*i+2])
			if v > 127 {
				return "", idbCaptureFailure("origin_not_known_first_party")
			}
			out[i] = byte(v)
		}
	}
	return string(out), nil
}
func idbCaptureVerifyOrigin(raw, salt []byte, top, client, endian string) error {
	var order binary.ByteOrder
	switch endian {
	case "little":
		order = binary.LittleEndian
	case "big":
		order = binary.BigEndian
	default:
		return idbCaptureFailure("explicit_origin_endian_required")
	}
	reader := idbOriginReader{raw: raw, order: order}
	for i := 0; i < 2; i++ {
		protocol, e := reader.asciiString()
		if e != nil {
			return e
		}
		host, e := reader.asciiString()
		if e != nil {
			return e
		}
		port, e := reader.boolean()
		if e != nil {
			return e
		}
		if port {
			if _, e = reader.take(2); e != nil {
				return e
			}
		}
		if protocol != "tauri" || host != "localhost" || port {
			return idbCaptureFailure("origin_tuple_mismatch")
		}
	}
	if reader.offset != len(raw) {
		return idbCaptureFailure("origin_metadata_trailing_bytes")
	}
	sum := sha256.Sum256(append([]byte(idbCaptureSourceOrigin), salt...))
	directory := base64.RawURLEncoding.EncodeToString(sum[:])
	if top != directory || client != directory {
		return idbCaptureFailure("origin_directory_hash_mismatch")
	}
	return nil
}
func (c indexedDBCapturer) captureBound(ctx context.Context, request BoundIndexedDBCaptureRequest) (result BoundIndexedDBCaptureResult, err error) {
	if !idbCaptureOriginDirectory.MatchString(request.TopDirectory) || !idbCaptureOriginDirectory.MatchString(request.ClientDirectory) {
		return result, idbCaptureFailure("explicit_origin_directories_required")
	}
	if request.ByteOrder != "little" && request.ByteOrder != "big" {
		return result, idbCaptureFailure("explicit_origin_endian_required")
	}
	relative := request.DatabaseRelative
	if relative == "" || relative == "." || filepath.IsAbs(relative) || filepath.Clean(relative) != relative {
		return result, idbCaptureFailure("database_relative_path_invalid")
	}
	for _, part := range strings.Split(relative, string(os.PathSeparator)) {
		if part == "." || part == ".." || part == "" {
			return result, idbCaptureFailure("database_relative_path_invalid")
		}
	}
	if e := idbCaptureCanonical(request.Origins, true); e != nil {
		return result, idbCaptureFailure("explicit_owned_Origins_required")
	}
	if idbCaptureInside(request.Workspace, request.Origins) || idbCaptureInside(request.Origins, request.Workspace) {
		return result, idbCaptureFailure("origin_output_workspace_overlap")
	}
	client := filepath.Join(request.Origins, request.TopDirectory, request.ClientDirectory)
	idb := filepath.Join(client, "IndexedDB")
	source := filepath.Join(idb, relative)
	for _, directory := range []string{client, idb, source} {
		if e := idbCaptureCanonical(directory, true); e != nil {
			return result, idbCaptureFailure("explicit_owned_source_directory_required")
		}
	}
	if !idbCaptureInside(source, idb) || source == idb {
		return result, idbCaptureFailure("database_outside_selected_IndexedDB")
	}
	budget := request.Deadline
	if budget == 0 {
		budget = 15 * time.Second
	}
	if budget <= 0 || budget > 60*time.Second {
		return result, idbCaptureFailure("bounded_capture_required")
	}
	bounded, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	saltPath, originPath := filepath.Join(request.Origins, "salt"), filepath.Join(client, "origin")
	salt, saltBefore, e := idbCaptureSmallMetadata(bounded, saltPath)
	if e != nil {
		return result, idbCaptureFailure("source_origin_salt_unavailable")
	}
	raw, originBefore, e := idbCaptureSmallMetadata(bounded, originPath)
	if e != nil {
		return result, idbCaptureFailure("source_origin_metadata_unavailable")
	}
	if e = idbCaptureVerifyOrigin(raw, salt, request.TopDirectory, request.ClientDirectory, request.ByteOrder); e != nil {
		return result, e
	}
	capture, e := c.capture(bounded, IndexedDBCaptureRequest{Source: source, Workspace: request.Workspace, Store: request.Store, ByteOrder: request.ByteOrder, MaxAttempts: request.MaxAttempts, Deadline: budget})
	if e != nil {
		return result, e
	}
	// A completed per-store cut is not a bound result if its surrounding origin
	// metadata changed. Remove only the unpublished output this call just owns.
	accepted := false
	defer func() {
		if !accepted {
			if cleanupErr := os.RemoveAll(capture.Directory); cleanupErr != nil {
				err = errors.Join(err, idbCaptureFailure("unbound_capture_cleanup_failed"))
			}
		}
	}()
	saltAfter, latestSalt, e := idbCaptureSmallMetadata(bounded, saltPath)
	if e != nil {
		return result, idbCaptureFailure("origin_binding_changed_during_capture")
	}
	originAfter, latestOrigin, e := idbCaptureSmallMetadata(bounded, originPath)
	if e != nil {
		return result, idbCaptureFailure("origin_binding_changed_during_capture")
	}
	if latestSalt != saltBefore || latestOrigin != originBefore || !bytes.Equal(salt, saltAfter) || !bytes.Equal(raw, originAfter) {
		return result, idbCaptureFailure("origin_binding_changed_during_capture")
	}
	if e = idbCaptureVerifyOrigin(originAfter, saltAfter, request.TopDirectory, request.ClientDirectory, request.ByteOrder); e != nil {
		return result, e
	}
	result = BoundIndexedDBCaptureResult{Version: 1, Capture: capture, OriginBindingVerified: true, SourceOrigin: idbCaptureSourceOrigin, SaltSHA256: saltBefore.SHA256, OriginMetadataSHA256: originBefore.SHA256, DatabaseRelative: relative}
	receipt, e := json.Marshal(result)
	if e != nil {
		return BoundIndexedDBCaptureResult{}, idbCaptureFailure("origin_receipt_encoding_failed")
	}
	if e = writeExclusive(filepath.Join(capture.Directory, "origin-binding.json"), receipt); e != nil {
		return BoundIndexedDBCaptureResult{}, idbCaptureFailure("origin_receipt_write_failed")
	}
	accepted = true
	return result, nil
}
