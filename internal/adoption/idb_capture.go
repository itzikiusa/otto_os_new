package adoption

// IndexedDB capture opens only frozen private clones through SQLite. The
// installed engine performs structured-clone decoding in a separate gate.
import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	sqlite3 "github.com/mattn/go-sqlite3"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

type IndexedDBCaptureRequest struct {
	Source, Workspace, Store, ByteOrder string
	MaxAttempts                         int
	Deadline                            time.Duration
}
type IndexedDBCaptureResult struct {
	Directory                          string   `json:"directory"`
	Store                              string   `json:"store"`
	PrivateBackupSHA256                string   `json:"private_backup_sha256"`
	DatabaseVersion                    uint64   `json:"database_version"`
	Attempt                            int      `json:"attempt"`
	CaptureWindow                      [2]int64 `json:"capture_window_monotonic_ns"`
	PerStoreSnapshot                   bool     `json:"per_store_snapshot"`
	OriginalSQLiteOpened               bool     `json:"original_SQLite_opened"`
	CommonInstantClaimed               bool     `json:"common_instant_claimed"`
	GlobalWriterQuiescenceClaimed      bool     `json:"global_writer_quiescence_claimed"`
	InstalledEngineTypedReadbackPassed bool     `json:"installed_engine_typed_readback_passed"`
	BlobFiles                          []string `json:"blob_files"`
	SourceBindingSHA256                string   `json:"source_binding_sha256"`
}

var ErrIndexedDBCaptureUnavailable = errors.New("indexeddb_capture_unavailable")
var idbCaptureChanged = errors.New("indexeddb_capture_generation_changed")
var idbCaptureClock = time.Now()
var idbCaptureBlob = regexp.MustCompile(`^[1-9][0-9]*\.blob$`)

const idbCaptureMain = "IndexedDB.sqlite3"

type idbCaptureIdentity struct {
	Device, Inode           uint64
	Size, Modified, Changed int64
	UID                     uint32
	Mode                    os.FileMode
}
type idbCaptureFile struct {
	Identity idbCaptureIdentity
	SHA256   string
}
type idbCaptureScan struct {
	Device, Inode uint64
	Files         map[string]idbCaptureFile
}
type indexedDBCapturer struct {
	clone func(string, string) error
	open  func(context.Context, string, bool) (*sql.DB, error)
}

func newIndexedDBCapturer() indexedDBCapturer {
	return indexedDBCapturer{clone: idbCaptureCloneFile, open: idbCaptureOpenSQLite}
}
func CaptureIndexedDBStore(ctx context.Context, req IndexedDBCaptureRequest) (IndexedDBCaptureResult, error) {
	return newIndexedDBCapturer().capture(ctx, req)
}
func idbCaptureFailure(code string) error {
	return fmt.Errorf("%w: %s", ErrIndexedDBCaptureUnavailable, code)
}
func (c indexedDBCapturer) capture(ctx context.Context, req IndexedDBCaptureRequest) (IndexedDBCaptureResult, error) {
	var empty IndexedDBCaptureResult
	if req.Store != "otto-editor-history" && req.Store != "otto-clip-history" || req.ByteOrder != "little" && req.ByteOrder != "big" {
		return empty, idbCaptureFailure("explicit_known_store_and_endian_required")
	}
	if req.MaxAttempts == 0 {
		req.MaxAttempts = 3
	}
	if req.Deadline == 0 {
		req.Deadline = 15 * time.Second
	}
	if req.MaxAttempts < 1 || req.MaxAttempts > 5 || req.Deadline <= 0 || req.Deadline > 60*time.Second {
		return empty, idbCaptureFailure("bounded_capture_required")
	}
	if c.clone == nil || c.open == nil {
		return empty, idbCaptureFailure("capture_backend_unavailable")
	}
	if e := idbCaptureCanonical(req.Source, true); e != nil {
		return empty, idbCaptureFailure("invalid_source_directory")
	}
	if e := idbCaptureCanonical(req.Workspace, true); e != nil {
		return empty, idbCaptureFailure("invalid_output_workspace")
	}
	info, e := os.Stat(req.Workspace)
	if e != nil || info.Mode().Perm() != 0700 || idbCaptureInside(req.Source, req.Workspace) || idbCaptureInside(req.Workspace, req.Source) {
		return empty, idbCaptureFailure("private_nonoverlapping_workspace_required")
	}
	bounded, cancel := context.WithTimeout(ctx, req.Deadline)
	defer cancel()
	for attempt := 1; attempt <= req.MaxAttempts; attempt++ {
		if e = bounded.Err(); e != nil {
			return empty, errors.Join(ErrIndexedDBCaptureUnavailable, e)
		}
		stage, e := os.MkdirTemp(req.Workspace, ".attempt-")
		if e != nil {
			return empty, idbCaptureFailure("private_attempt_creation_failed")
		}
		result, err := c.attempt(bounded, req, stage, attempt)
		if cleanupErr := os.RemoveAll(stage); cleanupErr != nil {
			return empty, idbCaptureFailure("private_attempt_cleanup_failed")
		}
		if err == nil {
			return result, nil
		}
		var sqliteError sqlite3.Error
		if errors.Is(err, idbCaptureChanged) || os.IsNotExist(err) || errors.As(err, &sqliteError) {
			continue
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return empty, errors.Join(ErrIndexedDBCaptureUnavailable, err)
		}
		if errors.Is(err, ErrIndexedDBCaptureUnavailable) {
			return empty, err
		}
		return empty, idbCaptureFailure("capture_failed")
	}
	return empty, idbCaptureFailure("bounded_per_store_capture_unavailable")
}
func (c indexedDBCapturer) attempt(ctx context.Context, req IndexedDBCaptureRequest, stage string, attempt int) (IndexedDBCaptureResult, error) {
	var empty IndexedDBCaptureResult
	raw, out := filepath.Join(stage, "raw"), filepath.Join(stage, "normalized")
	for _, path := range []string{raw, out} {
		if e := os.Mkdir(path, 0700); e != nil {
			return empty, e
		}
	}
	start := time.Since(idbCaptureClock).Nanoseconds()
	before, e := idbCaptureInventory(ctx, req.Source)
	if e != nil {
		return empty, e
	}
	names := make([]string, 0, len(before.Files))
	for name := range before.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if e = ctx.Err(); e != nil {
			return empty, e
		}
		target := filepath.Join(raw, name)
		if e = c.clone(filepath.Join(req.Source, name), target); e != nil {
			return empty, e
		}
		if e = os.Chmod(target, 0600); e != nil {
			return empty, e
		}
		cloned, e := idbCaptureRead(ctx, target)
		if e != nil {
			return empty, e
		}
		original := before.Files[name]
		if cloned.SHA256 != original.SHA256 {
			return empty, idbCaptureChanged
		}
		if cloned.Identity.Device == original.Identity.Device && cloned.Identity.Inode == original.Identity.Inode {
			return empty, idbCaptureFailure("hardlink_refused")
		}
	}
	after, e := idbCaptureInventory(ctx, req.Source)
	if e != nil {
		return empty, e
	}
	if !idbCaptureEqual(before, after) {
		return empty, idbCaptureChanged
	}
	end := time.Since(idbCaptureClock).Nanoseconds()
	if e = c.backup(ctx, filepath.Join(raw, idbCaptureMain), filepath.Join(out, idbCaptureMain)); e != nil {
		return empty, e
	}
	files, version, e := c.metadata(ctx, filepath.Join(out, idbCaptureMain), req.Store, req.ByteOrder)
	if e != nil {
		return empty, e
	}
	for _, name := range files {
		expected, ok := before.Files[name]
		if !ok {
			return empty, idbCaptureFailure("referenced_blob_missing")
		}
		target := filepath.Join(out, name)
		if e = c.clone(filepath.Join(raw, name), target); e != nil {
			return empty, e
		}
		if e = os.Chmod(target, 0600); e != nil {
			return empty, e
		}
		copied, e := idbCaptureRead(ctx, target)
		if e != nil {
			return empty, e
		}
		if copied.SHA256 != expected.SHA256 {
			return empty, idbCaptureFailure("private_blob_clone_changed")
		}
	}
	backup, e := idbCaptureRead(ctx, filepath.Join(out, idbCaptureMain))
	if e != nil {
		return empty, e
	}
	binding, e := json.Marshal(before)
	if e != nil {
		return empty, e
	}
	sum := sha256.Sum256(binding)
	target, e := os.MkdirTemp(req.Workspace, "capture-")
	if e != nil {
		return empty, e
	}
	if e = os.Remove(target); e != nil {
		return empty, e
	}
	result := IndexedDBCaptureResult{Directory: target, Store: req.Store, PrivateBackupSHA256: backup.SHA256, DatabaseVersion: version, Attempt: attempt, CaptureWindow: [2]int64{start, end}, PerStoreSnapshot: true, BlobFiles: files, SourceBindingSHA256: hex.EncodeToString(sum[:])}
	receipt, e := json.Marshal(result)
	if e != nil {
		return empty, e
	}
	if e = writeExclusive(filepath.Join(out, "capture-result.json"), receipt); e != nil {
		return empty, e
	}
	if e = ctx.Err(); e != nil {
		return empty, e
	}
	if e = os.Rename(out, target); e != nil {
		return empty, e
	}
	return result, nil
}
