package recap

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestArchiveUUIDIdentifiersMatchSourceForms(t *testing.T) {
	for _, id := range []string{"a0f9d678-61dd-46c4-9d73-fdbd2c28bc65", "a0f9d67861dd46c49d73fdbd2c28bc65", "urn:uuid:a0f9d678-61dd-46c4-9d73-fdbd2c28bc65", "{a0f9d678-61dd-46c4-9d73-fdbd2c28bc65}"} {
		if err := validID(id); err != nil {
			t.Fatalf("source UUID form rejected: %v", err)
		}
	}
	for _, id := range []string{"../archive", "", "not-a-uuid", " a0f9d678-61dd-46c4-9d73-fdbd2c28bc65"} {
		if err := validID(id); err == nil || err.Error() != "invalid: Invalid archive identifier" {
			t.Fatalf("wrong invalid-ID result: %v", err)
		}
	}
}

func TestArchivePrivateAtomicWriteAndStatOnlyRevisions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "archive")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := privateDir(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0700 {
		t.Fatal("archive directory permissions")
	}
	path := filepath.Join(dir, "draft.json")
	if revision, err := fileRevision(path); err != nil || revision != nil {
		t.Fatalf("missing file revision: %v", err)
	}
	if err := atomicWrite(path, []byte("original")); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatal("archive file permissions")
	}
	before, err := fileRevision(path)
	if err != nil || before == nil {
		t.Fatalf("revision unavailable: %v", err)
	}
	// The body is deliberately invalid JSON: revision must inspect metadata only.
	if err := atomicWrite(path, []byte("modified")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, err := fileRevision(path)
	if err != nil || after == nil || *before == *after {
		t.Fatal("same-size atomic replacement was not observed")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal("successful atomic write leaked staging file")
	}
}

func TestArchiveRevisionDetectsInPlaceWriteWithRestoredMtime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "draft.json")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	before, err := fileRevision(path)
	if err != nil || before == nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond) // Source test separates filesystem timestamp ticks.
	if err := os.WriteFile(path, []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, err := fileRevision(path)
	if err != nil || after == nil || *before == *after {
		t.Fatal("restored mtime hid in-place replacement")
	}
}

func TestArchiveRegularCheckAndRevisionRejectSymlinksWithoutReadingTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "outside")
	link := filepath.Join(dir, "draft.json")
	if err := os.WriteFile(target, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := regular(link); err == nil || err.Error() != "forbidden: Archive symlinks are not supported" {
		t.Fatalf("wrong symlink error: %v", err)
	}
	if _, err := fileRevision(link); err == nil || err.Error() != "forbidden: Archive files must be regular files" {
		t.Fatalf("wrong revision error: %v", err)
	}
	if err := regular(dir); err != nil {
		t.Fatal("source regular helper permits directories")
	}
	if _, err := fileRevision(dir); err == nil {
		t.Fatal("directory accepted as body revision")
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if _, err := fileRevision(link); err == nil {
		t.Fatal("dangling symlink mistaken for absent file")
	}
}
