package proof

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceMediaFileStoreDedupesAndGCs(t *testing.T) {
	s, store, _ := proofFixture(t)
	r := s.Repository().WithMediaDir(filepath.Join(t.TempDir(), "media"))
	ctx := context.Background()
	p, e := s.Gate(ctx, WorkItemManual, "media", "ws", "m", "u")
	if e != nil {
		t.Fatal(e)
	}
	a1, e := r.AddArtifact(ctx, p.ID, "ws", ArtifactDiff, "d", stringPtr("x"), ArtifactInfo, nil, "u")
	if e != nil {
		t.Fatal(e)
	}
	a2, e := r.AddArtifact(ctx, p.ID, "ws", ArtifactScreenshot, "s2", nil, ArtifactInfo, nil, "u")
	if e != nil {
		t.Fatal(e)
	}
	data := []byte("\x89PNG fake image")
	sha := BytesSHA256(data)
	for _, a := range []Artifact{a1, a2} {
		if _, e = r.AddBlob(ctx, a.ID, "ws", sha, "image/png", data); e != nil {
			t.Fatal(e)
		}
	}
	files, size := r.MediaStoreSize()
	if files != 1 || size != uint64(len(data)) {
		t.Fatal(files, size)
	}
	var inline int
	if e := store.Reader.QueryRowContext(ctx, "SELECT SUM(length(data)) FROM proof_blobs").Scan(&inline); e != nil || inline != 0 {
		t.Fatal("file-stored bytes remained inline", inline, e)
	}
	blob, e := r.BlobForArtifact(ctx, a2.ID)
	if e != nil || blob == nil || !bytes.Equal(blob.Data, data) {
		t.Fatal("file read failed", e)
	}
	if e = r.DeleteArtifact(ctx, a1.ID); e != nil {
		t.Fatal(e)
	}
	if n, e := r.GCMediaFiles(ctx, 0); e != nil || n != 0 {
		t.Fatal("still-referenced file collected", n, e)
	}
	if e = r.DeleteArtifact(ctx, a2.ID); e != nil {
		t.Fatal(e)
	}
	if n, e := r.GCMediaFiles(ctx, time.Hour); e != nil || n != 0 {
		t.Fatal("young unreferenced file collected", n, e)
	}
	if n, e := r.GCMediaFiles(ctx, 0); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	files, size = r.MediaStoreSize()
	if files != 0 || size != 0 {
		t.Fatal(files, size)
	}
}
func TestSourceLegacyInlineMediaMigratesWithoutDroppingCorruptBytes(t *testing.T) {
	s, store, _ := proofFixture(t)
	ctx := context.Background()
	legacy := s.Repository()
	p, e := s.Gate(ctx, WorkItemManual, "legacy", "ws", "m", "u")
	if e != nil {
		t.Fatal(e)
	}
	a1, e := legacy.AddArtifact(ctx, p.ID, "ws", ArtifactDiff, "one", stringPtr("x"), ArtifactInfo, nil, "u")
	if e != nil {
		t.Fatal(e)
	}
	a2, e := legacy.AddArtifact(ctx, p.ID, "ws", ArtifactDiff, "two", stringPtr("x"), ArtifactInfo, nil, "u")
	if e != nil {
		t.Fatal(e)
	}
	good := []byte("good bytes")
	if _, e = legacy.AddBlob(ctx, a1.ID, "ws", BytesSHA256(good), "image/png", good); e != nil {
		t.Fatal(e)
	}
	if _, e = legacy.AddBlob(ctx, a2.ID, "ws", strings.Repeat("0", 64), "image/png", []byte("other")); e != nil {
		t.Fatal(e)
	}
	r := legacy.WithMediaDir(t.TempDir())
	before, e := r.BlobForArtifact(ctx, a1.ID)
	if e != nil || before == nil || !bytes.Equal(before.Data, good) {
		t.Fatal(e)
	}
	moved := 0
	var cursor *string
	for i := 0; i < 3; i++ {
		n, next, e := r.MigrateMediaBatch(ctx, cursor, 1)
		if e != nil {
			t.Fatal(e)
		}
		moved += n
		cursor = next
	}
	if moved != 1 {
		t.Fatal("corrupt row moved or blocked cursor", moved)
	}
	if n, next, e := r.MigrateMediaBatch(ctx, nil, 10); e != nil || n != 0 || next != nil {
		t.Fatal(n, next, e)
	}
	for _, tc := range []struct {
		id   string
		data []byte
	}{{a1.ID, good}, {a2.ID, []byte("other")}} {
		blob, e := r.BlobForArtifact(ctx, tc.id)
		if e != nil || blob == nil || !bytes.Equal(blob.Data, tc.data) {
			t.Fatal("migration lost source bytes", e)
		}
	}
	var stored int
	if e := store.Reader.QueryRowContext(ctx, "SELECT SUM(stored) FROM proof_blobs").Scan(&stored); e != nil || stored != 1 {
		t.Fatal(stored, e)
	}
}
