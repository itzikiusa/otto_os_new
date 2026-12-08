package secrets

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSourceAdminModeAndMissingDiagnostics(t *testing.T) {
	t.Run("reset-mode", func(t *testing.T) {
		_, c := Open(t.TempDir(), Options{Mode: "file", Backend: fake()})
		_, err := c.ResetStore()
		want := "secrets are not in the encrypted store — nothing to reset"
		if !errors.Is(err, ErrConflict) || err.Error() != want {
			t.Fatalf("source reset mode: %v", err)
		}
	})
	t.Run("migrate-mode", func(t *testing.T) {
		_, c := Open(t.TempDir(), Options{Mode: "encrypted", Backend: fake()})
		_, err := c.MigrateToEncrypted()
		want := "secrets are not in the plaintext store — nothing to migrate"
		if !errors.Is(err, ErrConflict) || err.Error() != want {
			t.Fatalf("source migrate mode: %v", err)
		}
	})
	t.Run("missing-plaintext", func(t *testing.T) {
		b := fake()
		_, c := Open(t.TempDir(), Options{Mode: "file", Backend: b})
		_, err := c.MigrateToEncrypted()
		if !errors.Is(err, ErrInvalid) || err.Error() != "no plaintext secrets.json to migrate" {
			t.Fatalf("source missing plaintext: %v", err)
		}
		if b.gets != 0 || b.adds != 0 {
			t.Fatal("missing plaintext touched master key")
		}
	})
	t.Run("missing-file-operation", func(t *testing.T) {
		_, _, err := MigrateFiles(t.TempDir(), MasterKey{})
		if !errors.Is(err, ErrInvalid) || err.Error() != "no plaintext secrets.json to migrate" {
			t.Fatalf("source file operation: %v", err)
		}
	})
	t.Run("already-running", func(t *testing.T) {
		_, c := Open(t.TempDir(), Options{Mode: "file", Backend: fake()})
		c.migrating.Store(true)
		defer c.migrating.Store(false)
		_, err := c.MigrateToEncrypted()
		if !errors.Is(err, ErrConflict) || err.Error() != "a secrets migration is already running" {
			t.Fatalf("source busy migration: %v", err)
		}
	})
}
func TestSourceMigrationConflictNamesFirstSortedReferenceAndPreservesFiles(t *testing.T) {
	dir := t.TempDir()
	p := NewFileStore(dir)
	for _, k := range []string{"z-last-ref", "a-first-ref"} {
		if err := p.Put(k, "private-plaintext-value"); err != nil {
			t.Fatal(err)
		}
	}
	key := MasterKey{}
	raw, err := Seal(key, map[string]string{"z-last-ref": "private-encrypted-value", "a-first-ref": "private-encrypted-value"})
	if err != nil {
		t.Fatal(err)
	}
	if err = writeAtomic(filepath.Join(dir, EncryptedFile), raw); err != nil {
		t.Fatal(err)
	}
	plain, err := os.ReadFile(filepath.Join(dir, PlaintextFile))
	if err != nil {
		t.Fatal(err)
	}
	want := "secret 'a-first-ref' differs between secrets.json and secrets.enc — resolve it before migrating (nothing was changed)"
	for n := 0; n < 16; n++ {
		_, _, err = MigrateFiles(dir, key)
		if !errors.Is(err, ErrConflict) || err.Error() != want {
			t.Fatalf("source ordered conflict %d: %v", n, err)
		}
	}
	got, _ := os.ReadFile(filepath.Join(dir, PlaintextFile))
	enc, _ := os.ReadFile(filepath.Join(dir, EncryptedFile))
	if !bytes.Equal(got, plain) || !bytes.Equal(enc, raw) || exists(filepath.Join(dir, MigrationBackupFile)) {
		t.Fatal("conflict mutated source files")
	}
}
func TestSourceMigrationReadbackFailureDiagnostic(t *testing.T) {
	dir := t.TempDir()
	if err := NewFileStore(dir).Put("private-ref", "private-value"); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(dir, PlaintextFile))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = migrateFilesWith(dir, MasterKey{}, func(string, MasterKey) (map[string]string, bool, error) { return map[string]string{}, true, nil })
	want := "secrets migration: encrypted store did not read back — plaintext kept, nothing was changed"
	if err == nil || err.Error() != want {
		t.Fatalf("source readback failure: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, PlaintextFile))
	if !bytes.Equal(before, after) {
		t.Fatal("failed readback retired plaintext")
	}
}
func TestSourceReadableResetDiagnostic(t *testing.T) {
	_, c := Open(t.TempDir(), Options{Mode: "encrypted", Backend: fake()})
	if err := c.Put("private-ref", "private-value"); err != nil {
		t.Fatal(err)
	}
	_, err := c.ResetStore()
	want := "secrets.enc is readable with the current master key; nothing to reset"
	if !errors.Is(err, ErrConflict) || err.Error() != want {
		t.Fatalf("source readable reset: %v", err)
	}
}
func TestSourceResetOrphanNameUsesUnixSecondsAndPreservesBytes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, EncryptedFile)
	raw := []byte("private-unreadable-generation")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	store := NewEncryptedStore(dir, cell(fake()))
	before := time.Now().Unix()
	aside, err := store.SetAsideUnreadable()
	after := time.Now().Unix()
	if err != nil {
		t.Fatal(err)
	}
	prefix := EncryptedFile + ".orphaned-"
	if !strings.HasPrefix(filepath.Base(aside), prefix) {
		t.Fatal("source orphan name", aside)
	}
	seconds, err := strconv.ParseInt(strings.TrimPrefix(filepath.Base(aside), prefix), 10, 64)
	if err != nil || seconds < before || seconds > after {
		t.Errorf("source orphan suffix not Unix seconds: %s", filepath.Base(aside))
	}
	got, err := os.ReadFile(aside)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatal("source reset failed to preserve original bytes", err)
	}
}

// Same-second recovery must keep both generations. The source seconds name is
// retained, but the user's no-overwrite requirement takes precedence over the
// original replacing rename on a collision.
func TestSourceResetSameSecondCollisionKeepsBothGenerations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, EncryptedFile)
	raw := []byte("private-current-orphan")
	previous := []byte("private-previous-orphan")
	fixed := time.Unix(1730000000, 123)
	aside := path + ".orphaned-1730000000"
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(aside, previous, 0600); err != nil {
		t.Fatal(err)
	}
	store := NewEncryptedStore(dir, cell(fake()))
	got, err := store.setAsideUnreadableWithClock(func() time.Time { return fixed })
	if err == nil || got != "" || !errors.Is(err, os.ErrExist) || !strings.HasPrefix(err.Error(), "secrets.enc set aside: ") {
		t.Errorf("collision must explicitly refuse replacement, got %q %v", got, err)
	}
	current, e := os.ReadFile(path)
	old, e2 := os.ReadFile(aside)
	if e != nil || e2 != nil || !bytes.Equal(current, raw) || !bytes.Equal(old, previous) {
		t.Fatal("collision replaced or moved an existing generation", e, e2)
	}
}
func TestSourceResetPreEpochNameUsesZero(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, EncryptedFile)
	if err := os.WriteFile(path, []byte("private-unreadable-generation"), 0600); err != nil {
		t.Fatal(err)
	}
	store := NewEncryptedStore(dir, cell(fake()))
	got, err := store.setAsideUnreadableWithClock(func() time.Time { return time.Unix(-1, 0) })
	if err != nil || filepath.Base(got) != EncryptedFile+".orphaned-0" {
		t.Fatal("pre-epoch source name", got, err)
	}
}
