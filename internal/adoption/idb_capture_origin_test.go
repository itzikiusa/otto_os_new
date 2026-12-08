package adoption

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func idbBoundFixture(t *testing.T) (*idbCaptureFixture, BoundIndexedDBCaptureRequest, string) {
	t.Helper()
	f := newIDBCaptureFixture(t)
	f.db.Close()
	origins := filepath.Join(f.root, "Origins")
	salt := []byte("known-owned-synthetic-salt")
	sum := sha256.Sum256(append([]byte("tauri://localhost"), salt...))
	hash := base64.RawURLEncoding.EncodeToString(sum[:])
	client := filepath.Join(origins, hash, hash)
	if e := os.MkdirAll(filepath.Join(client, "IndexedDB"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(origins, "salt"), salt, 0600); e != nil {
		t.Fatal(e)
	}
	var meta bytes.Buffer
	for i := 0; i < 2; i++ {
		for _, s := range []string{"tauri", "localhost"} {
			if e := binary.Write(&meta, binary.LittleEndian, uint32(len(s))); e != nil {
				t.Fatal(e)
			}
			meta.WriteByte(1)
			meta.WriteString(s)
		}
		meta.WriteByte(0)
	}
	origin := filepath.Join(client, "origin")
	if e := os.WriteFile(origin, meta.Bytes(), 0600); e != nil {
		t.Fatal(e)
	}
	source := filepath.Join(client, "IndexedDB", "actual-existing-database-directory")
	if e := os.Rename(f.source, source); e != nil {
		t.Fatal(e)
	}
	f.source = source
	return f, BoundIndexedDBCaptureRequest{Origins: origins, TopDirectory: hash, ClientDirectory: hash, DatabaseRelative: "actual-existing-database-directory", Workspace: f.out, Store: "otto-editor-history", ByteOrder: "little", MaxAttempts: 3, Deadline: f.request().Deadline}, origin
}
func TestIndexedDBBoundCaptureVerifiesBothOriginTuplesAndHashes(t *testing.T) {
	f, req, _ := idbBoundFixture(t)
	worker := newIndexedDBCapturer()
	worker.clone = idbCopyFile
	r, e := worker.captureBound(context.Background(), req)
	if e != nil {
		t.Fatal(e)
	}
	if !r.OriginBindingVerified || r.SourceOrigin != "tauri://localhost" || r.DatabaseRelative != req.DatabaseRelative || r.SaltSHA256 == "" || r.OriginMetadataSHA256 == "" || idbOutputValue(t, r.Capture) != 1 {
		t.Fatal("bound result not tied to actual metadata and capture")
	}
	if _, e = os.Stat(filepath.Join(r.Capture.Directory, "origin-binding.json")); e != nil {
		t.Fatal(e)
	}
	_ = f
}
func TestIndexedDBBoundCaptureRejectsHashTupleAndTraversalConfusion(t *testing.T) {
	for _, kind := range []string{"top-hash", "client-hash", "second-origin", "relative-traversal", "endian"} {
		t.Run(kind, func(t *testing.T) {
			_, req, origin := idbBoundFixture(t)
			switch kind {
			case "top-hash":
				req.TopDirectory = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
			case "client-hash":
				req.ClientDirectory = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
			case "second-origin":
				raw, e := os.ReadFile(origin)
				if e != nil {
					t.Fatal(e)
				}
				raw[len(raw)-2] = 'X'
				if e = os.WriteFile(origin, raw, 0600); e != nil {
					t.Fatal(e)
				}
			case "relative-traversal":
				req.DatabaseRelative = "../outside"
			case "endian":
				req.ByteOrder = "big"
			}
			worker := newIndexedDBCapturer()
			worker.clone = idbCopyFile
			if _, e := worker.captureBound(context.Background(), req); e == nil {
				t.Fatal("unbound source accepted", kind)
			}
		})
	}
}
func TestIndexedDBBoundCaptureRefusesChangedOriginAroundStoreCut(t *testing.T) {
	f, req, origin := idbBoundFixture(t)
	worker := newIndexedDBCapturer()
	changed := false
	worker.clone = func(a, b string) error {
		if e := idbCopyFile(a, b); e != nil {
			return e
		}
		if filepath.Base(a) == "IndexedDB.sqlite3" && !changed {
			changed = true
			raw, e := os.ReadFile(origin)
			if e != nil {
				return e
			}
			return os.WriteFile(origin, append(raw, 0), 0600)
		}
		return nil
	}
	if _, e := worker.captureBound(context.Background(), req); e == nil {
		t.Fatal("origin changed after admission but bound capture succeeded")
	}
	if !changed {
		t.Fatal("actual capture did not reach metadata race control")
	}
	matches, _ := filepath.Glob(filepath.Join(f.out, "capture-*"))
	if len(matches) != 0 {
		t.Fatal("unbound successful capture output retained")
	}
}
