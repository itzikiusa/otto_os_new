package adoption

import (
	"context"
	"database/sql"
	_ "github.com/mattn/go-sqlite3"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type idbCaptureFixture struct {
	root, source, out string
	db                *sql.DB
}

func newIDBCaptureFixture(t *testing.T) *idbCaptureFixture {
	t.Helper()
	root, e := os.MkdirTemp("", "otto-go-idbcapture-")
	if e != nil {
		t.Fatal(e)
	}
	createdRoot := root
	t.Cleanup(func() { os.RemoveAll(createdRoot) })
	root, e = filepath.EvalSymlinks(root)
	if e != nil {
		t.Fatal(e)
	}
	source, out := filepath.Join(root, "source"), filepath.Join(root, "out")
	for _, p := range []string{source, out} {
		if e = os.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	db, e := sql.Open("sqlite3", filepath.Join(source, "IndexedDB.sqlite3"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	_, e = db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE IDBDatabaseInfo(key TEXT,value);CREATE TABLE BlobFiles(blobURL TEXT,fileName TEXT);CREATE TABLE FileSystemHandleRecords(path TEXT);CREATE TABLE BlobRecords(objectStoreRow INTEGER,blobURL TEXT);CREATE TABLE ObjectStoreInfo(id INTEGER,name TEXT,keyPath BLOB,autoInc INTEGER);CREATE TABLE Records(value INTEGER);INSERT INTO IDBDatabaseInfo VALUES('MetadataVersion','2');INSERT INTO IDBDatabaseInfo VALUES('DatabaseVersion','1');INSERT INTO Records VALUES(1);`)
	if e != nil {
		t.Fatal(e)
	}
	var name []byte
	for _, r := range []rune("otto-editor-history") {
		name = append(name, byte(r), 0)
	}
	if _, e = db.Exec("INSERT INTO IDBDatabaseInfo VALUES('DatabaseName',?)", name); e != nil {
		t.Fatal(e)
	}
	return &idbCaptureFixture{root, source, out, db}
}
func (f *idbCaptureFixture) request() IndexedDBCaptureRequest {
	return IndexedDBCaptureRequest{Source: f.source, Workspace: f.out, Store: "otto-editor-history", ByteOrder: "little", MaxAttempts: 3, Deadline: 15 * time.Second}
}
func idbCopyFile(a, b string) error {
	in, e := os.Open(a)
	if e != nil {
		return e
	}
	defer in.Close()
	out, e := os.OpenFile(b, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}
func idbOutputValue(t *testing.T, r IndexedDBCaptureResult) int {
	t.Helper()
	db, e := sql.Open("sqlite3", filepath.Join(r.Directory, "IndexedDB.sqlite3")+"?mode=ro")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	var v int
	if e = db.QueryRow("SELECT value FROM Records").Scan(&v); e != nil {
		t.Fatal(e)
	}
	return v
}
func idbSyntheticCapture(t *testing.T, f *idbCaptureFixture, copyFn func(string, string) error) (IndexedDBCaptureResult, error) {
	t.Helper()
	worker := newIndexedDBCapturer()
	worker.clone = copyFn
	return worker.capture(context.Background(), f.request())
}

func TestIndexedDBCaptureWALAndNoOriginalSQLiteOpen(t *testing.T) {
	f := newIDBCaptureFixture(t)
	worker := newIndexedDBCapturer()
	worker.clone = idbCopyFile
	originalOpen := worker.open
	opens := 0
	worker.open = func(ctx context.Context, path string, readOnly bool) (*sql.DB, error) {
		opens++
		if path == f.source || strings.HasPrefix(path, f.source+string(os.PathSeparator)) {
			t.Fatal("original SQLite opened", path)
		}
		return originalOpen(ctx, path, readOnly)
	}
	r, e := worker.capture(context.Background(), f.request())
	if e != nil {
		t.Fatal(e)
	}
	if idbOutputValue(t, r) != 1 || opens == 0 {
		t.Fatal("committed WAL/private backup not used")
	}
	if r.OriginalSQLiteOpened || !r.PerStoreSnapshot || r.InstalledEngineTypedReadbackPassed {
		t.Fatal("false original/engine/snapshot receipt")
	}
	if _, e = os.Stat(filepath.Join(f.source, "capture-result.json")); !os.IsNotExist(e) {
		t.Fatal("source report written")
	}
}
func TestIndexedDBCaptureActualAPFS(t *testing.T) {
	f := newIDBCaptureFixture(t)
	r, e := CaptureIndexedDBStore(context.Background(), f.request())
	if runtime.GOOS != "darwin" {
		if e == nil {
			t.Fatal("unsupported platform must not silently stream-copy")
		}
		return
	}
	if e != nil {
		t.Fatal(e)
	}
	a, e := os.Stat(filepath.Join(f.source, "IndexedDB.sqlite3"))
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.Stat(filepath.Join(r.Directory, "IndexedDB.sqlite3"))
	if e != nil {
		t.Fatal(e)
	}
	if os.SameFile(a, b) {
		t.Fatal("hardlink accepted")
	}
	if idbOutputValue(t, r) != 1 {
		t.Fatal("actual APFS capture lost WAL")
	}
}
func TestIndexedDBCaptureWriterBetweenMainAndWAL(t *testing.T) {
	f := newIDBCaptureFixture(t)
	begin, done, stop := make(chan struct{}), make(chan error, 1), make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-begin:
			db, e := sql.Open("sqlite3", filepath.Join(f.source, "IndexedDB.sqlite3"))
			if e == nil {
				_, e = db.Exec("UPDATE Records SET value=2")
				db.Close()
			}
			done <- e
		case <-stop:
			done <- nil
		}
	}()
	changed := false
	copyFn := func(a, b string) error {
		if e := idbCopyFile(a, b); e != nil {
			return e
		}
		if filepath.Base(a) == "IndexedDB.sqlite3" && !changed {
			changed = true
			close(begin)
			select {
			case e := <-done:
				return e
			case <-time.After(3 * time.Second):
				t.Error("writer barrier timeout")
			}
		}
		return nil
	}
	r, e := idbSyntheticCapture(t, f, copyFn)
	if e != nil {
		t.Fatal(e)
	}
	if !changed || r.Attempt < 2 || idbOutputValue(t, r) != 2 {
		t.Fatal("torn capture accepted instead of retrying committed writer")
	}
}
func TestIndexedDBCapturePerpetualWriterBounded(t *testing.T) {
	f := newIDBCaptureFixture(t)
	worker := newIndexedDBCapturer()
	count := 0
	worker.clone = func(a, b string) error {
		if e := idbCopyFile(a, b); e != nil {
			return e
		}
		if filepath.Base(a) == "IndexedDB.sqlite3" {
			count++
			_, e := f.db.Exec("UPDATE Records SET value=value+1")
			return e
		}
		return nil
	}
	req := f.request()
	req.MaxAttempts = 2
	if _, e := worker.capture(context.Background(), req); e == nil {
		t.Fatal("unstable source accepted")
	}
	if count != 2 {
		t.Fatal("wrong bounded attempt count", count)
	}
	matches, _ := filepath.Glob(filepath.Join(f.out, "capture-*"))
	if len(matches) != 0 {
		t.Fatal("partial success published")
	}
}
func TestIndexedDBCaptureSameSizeBlobRace(t *testing.T) {
	f := newIDBCaptureFixture(t)
	blob := filepath.Join(f.source, "7.blob")
	if e := os.WriteFile(blob, []byte("old"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := f.db.Exec("INSERT INTO BlobFiles VALUES('blob:owned','7.blob')"); e != nil {
		t.Fatal(e)
	}
	changed := false
	r, e := idbSyntheticCapture(t, f, func(a, b string) error {
		if e := idbCopyFile(a, b); e != nil {
			return e
		}
		if filepath.Base(a) == "7.blob" && !changed {
			changed = true
			return os.WriteFile(blob, []byte("new"), 0600)
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	actual, e := os.ReadFile(filepath.Join(r.Directory, "7.blob"))
	if e != nil || string(actual) != "new" || r.Attempt < 2 {
		t.Fatal("same-size blob race not retried")
	}
}
func TestIndexedDBCaptureMissingAndTraversalBlobsRefused(t *testing.T) {
	for _, name := range []string{"7.blob", "../outside"} {
		t.Run(name, func(t *testing.T) {
			f := newIDBCaptureFixture(t)
			if _, e := f.db.Exec("INSERT INTO BlobFiles VALUES('blob:owned',?)", name); e != nil {
				t.Fatal(e)
			}
			if _, e := idbSyntheticCapture(t, f, idbCopyFile); e == nil {
				t.Fatal("missing/escaping blob accepted")
			}
		})
	}
}
func TestIndexedDBCaptureFilesystemHandlesRefused(t *testing.T) {
	f := newIDBCaptureFixture(t)
	if _, e := f.db.Exec("INSERT INTO FileSystemHandleRecords VALUES('owned handle')"); e != nil {
		t.Fatal(e)
	}
	if _, e := idbSyntheticCapture(t, f, idbCopyFile); e == nil {
		t.Fatal("unsupported external handle accepted")
	}
}
func TestIndexedDBCaptureBlobDeletionAndReferenceChange(t *testing.T) {
	f := newIDBCaptureFixture(t)
	blob := filepath.Join(f.source, "9.blob")
	if e := os.WriteFile(blob, []byte("remove"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := f.db.Exec("INSERT INTO BlobFiles VALUES('blob:owned','9.blob')"); e != nil {
		t.Fatal(e)
	}
	changed := false
	r, e := idbSyntheticCapture(t, f, func(a, b string) error {
		if e := idbCopyFile(a, b); e != nil {
			return e
		}
		if filepath.Base(a) == "IndexedDB.sqlite3" && !changed {
			changed = true
			if _, e := f.db.Exec("DELETE FROM BlobFiles"); e != nil {
				return e
			}
			return os.Remove(blob)
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	if r.Attempt < 2 {
		t.Fatal("deletion did not retry")
	}
	if _, e = os.Stat(filepath.Join(r.Directory, "9.blob")); !os.IsNotExist(e) {
		t.Fatal("unreferenced deleted blob copied")
	}
}
func TestIndexedDBCaptureIndependentWindows(t *testing.T) {
	f := newIDBCaptureFixture(t)
	a, e := idbSyntheticCapture(t, f, idbCopyFile)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.db.Exec("UPDATE Records SET value=10"); e != nil {
		t.Fatal(e)
	}
	b, e := idbSyntheticCapture(t, f, idbCopyFile)
	if e != nil {
		t.Fatal(e)
	}
	if a.CommonInstantClaimed || b.CommonInstantClaimed || a.GlobalWriterQuiescenceClaimed || b.GlobalWriterQuiescenceClaimed || a.CaptureWindow[1] >= b.CaptureWindow[0] || a.PrivateBackupSHA256 == b.PrivateBackupSHA256 {
		t.Fatal("independent epochs relabelled as common/quiescent snapshot")
	}
	if idbOutputValue(t, a) != 1 || idbOutputValue(t, b) != 10 {
		t.Fatal("independent snapshot contents lost")
	}
}

func TestIndexedDBCaptureFixtureUsesIsolatedEnvironmentTemp(t *testing.T) {
	parent, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	// Go chooses the OS-specific standard temp environment. Set all three so
	// this regression is portable without changing capture platform policy.
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, parent)
	}
	f := newIDBCaptureFixture(t)
	if filepath.Dir(f.root) != parent {
		t.Fatalf("fixture escaped selected temporary root: %q", f.root)
	}
	for _, path := range []string{f.root, f.source, f.out} {
		info, e := os.Stat(path)
		if e != nil || info.Mode().Perm() != 0700 {
			t.Fatal("fixture directories must remain private", e)
		}
	}
	result, e := idbSyntheticCapture(t, f, idbCopyFile)
	if e != nil {
		t.Fatal(e)
	}
	if idbOutputValue(t, result) != 1 || result.OriginalSQLiteOpened || result.InstalledEngineTypedReadbackPassed {
		t.Fatal("relocated fixture changed private capture semantics")
	}
}
