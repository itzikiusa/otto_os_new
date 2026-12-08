package adoption

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestIndexedDBCaptureInstalledEngineSchemaVectors(t *testing.T) {
	for _, v := range []struct {
		name, compressed, sha string
		rows                  int
	}{
		{"otto-clip-history", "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", "5e538840757e4a5ada04fec82b2fdcb73fa29ac33eaaaf44b2903131f9d91ea4", 1},
		{"otto-editor-history", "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", "e68d755ef4ac57df606e436484f880be499bc0bb4888e65625f2647daf090e9e", 2},
	} {
		t.Run(v.name, func(t *testing.T) {
			f := newIDBCaptureFixture(t)
			f.db.Close()
			for _, suffix := range []string{"", "-wal", "-shm"} {
				os.Remove(filepath.Join(f.source, "IndexedDB.sqlite3") + suffix)
			}
			packed, e := base64.StdEncoding.DecodeString(v.compressed)
			if e != nil {
				t.Fatal(e)
			}
			gz, e := gzip.NewReader(bytes.NewReader(packed))
			if e != nil {
				t.Fatal(e)
			}
			raw, e := io.ReadAll(gz)
			if e != nil {
				t.Fatal(e)
			}
			gz.Close()
			if fmt.Sprintf("%x", sha256.Sum256(raw)) != v.sha {
				t.Fatal("installed-engine vector provenance digest mismatch")
			}
			if e = os.WriteFile(filepath.Join(f.source, "IndexedDB.sqlite3"), raw, 0600); e != nil {
				t.Fatal(e)
			}
			req := f.request()
			req.Store = v.name
			worker := newIndexedDBCapturer()
			worker.clone = idbCopyFile
			r, e := worker.capture(context.Background(), req)
			if e != nil {
				t.Fatal(e)
			}
			if r.DatabaseVersion != 1 || r.InstalledEngineTypedReadbackPassed {
				t.Fatal("actual schema version or false native readback")
			}
			db, e := sql.Open("sqlite3", filepath.Join(r.Directory, "IndexedDB.sqlite3")+"?mode=ro")
			if e != nil {
				t.Fatal(e)
			}
			defer db.Close()
			var count int
			if e = db.QueryRow("SELECT count(*) FROM Records NOT INDEXED").Scan(&count); e != nil || count != v.rows {
				t.Fatal("actual-engine Records rows not preserved", count, e)
			}
			baseline := filepath.Join(f.root, "expected-private-vector.sqlite3")
			if e = os.WriteFile(baseline, raw, 0600); e != nil {
				t.Fatal(e)
			}
			expectedDB, e := sql.Open("sqlite3", baseline+"?mode=ro")
			if e != nil {
				t.Fatal(e)
			}
			defer expectedDB.Close()
			expectedRows := idbVectorOpaqueRows(t, expectedDB)
			actualRows := idbVectorOpaqueRows(t, db)
			if len(expectedRows) != v.rows || len(actualRows) != v.rows || strings.Join(expectedRows, ":") != strings.Join(actualRows, ":") {
				t.Fatal("actual-engine opaque key/value bytes changed during private capture")
			}
		})
	}
}

// Records has an INTEGER PRIMARY KEY rowid. Its separate RecordsIndex inherits
// IDBKEY from key TEXT; no key comparison is needed for an opaque table scan.
// Keep that unimplemented engine comparator out of validation rather than
// registering a fake collation or decoding any structured-clone payload.
func idbVectorOpaqueRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, e := db.Query("SELECT key,value FROM Records NOT INDEXED")
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	result := []string{}
	for rows.Next() {
		var key, value []byte
		if e = rows.Scan(&key, &value); e != nil {
			t.Fatal(e)
		}
		h := sha256.New()
		fmt.Fprintf(h, "%d:", len(key))
		h.Write(key)
		fmt.Fprintf(h, "%d:", len(value))
		h.Write(value)
		result = append(result, fmt.Sprintf("%x", h.Sum(nil)))
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	sort.Strings(result)
	return result
}
