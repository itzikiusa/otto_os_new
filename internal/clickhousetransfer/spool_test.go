package clickhousetransfer

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOwnedSpoolBoundedSeekableAndCleaned(t *testing.T) {
	root := filepath.Join(t.TempDir(), "transfers")
	s, e := NewSpooler(root, 5)
	if e != nil {
		t.Fatal(e)
	}
	sp, e := s.Spool(context.Background(), io.NopCloser(strings.NewReader("a\x00\xffbc")))
	if e != nil {
		t.Fatal(e)
	}
	if sp.Size != 5 {
		t.Fatal(sp.Size)
	}
	f, e := sp.Open()
	if e != nil {
		t.Fatal(e)
	}
	_, _ = f.Seek(2, io.SeekStart)
	raw, e := io.ReadAll(f)
	_ = f.Close()
	if e != nil || string(raw) != "\xffbc" {
		t.Fatalf("%q %v", raw, e)
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 1 {
		t.Fatal(entries)
	}
	info, _ := entries[0].Info()
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	if e = sp.Close(); e != nil {
		t.Fatal(e)
	}
	_ = sp.Close()
	entries, _ = os.ReadDir(root)
	if len(entries) != 0 {
		t.Fatal("spool not removed")
	}
	if _, e = sp.Open(); e == nil {
		t.Fatal("closed spool reopened")
	}
}
func TestSpoolLimitAndCancellationRemovePartial(t *testing.T) {
	root := filepath.Join(t.TempDir(), "transfers")
	s, _ := NewSpooler(root, 3)
	if _, e := s.Spool(context.Background(), io.NopCloser(strings.NewReader("1234"))); e == nil {
		t.Fatal("size limit ignored")
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 0 {
		t.Fatal("failed spool retained")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := s.Spool(ctx, io.NopCloser(strings.NewReader("ok"))); e == nil {
		t.Fatal("cancel ignored")
	}
	entries, _ = os.ReadDir(root)
	if len(entries) != 0 {
		t.Fatal("cancelled spool retained")
	}
}

func TestSpoolProgressReflectsPersistedArtifactBytes(t *testing.T) {
	s, e := NewSpooler(filepath.Join(t.TempDir(), "spool"), 100)
	if e != nil {
		t.Fatal(e)
	}
	var count uint64
	ctx := context.WithValue(context.Background(), progressKey{}, func(p progressUpdate) {
		if p.stage != "spooling" {
			t.Errorf("unexpected stage %q", p.stage)
		}
		count += p.bytes
	})
	sp, e := s.Spool(ctx, io.NopCloser(strings.NewReader("a\x00\xff\n")))
	if e != nil {
		t.Fatal(e)
	}
	defer sp.Close()
	if count != 4 || sp.Size != 4 {
		t.Fatalf("progress%d size%d", count, sp.Size)
	}
}
