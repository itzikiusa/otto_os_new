package secrets

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRuntimeMigrationSwitchesAndRetiresOnlyItsOwnFixture(t *testing.T) {
	dir := t.TempDir()
	b := fake()
	cache, control := Open(dir, Options{Mode: "file", Backend: b})
	if e := cache.Put("conn-a", "pw-one"); e != nil {
		t.Fatal(e)
	}
	cache.Put("chan-b", "pw-two")
	st := control.Status()
	if !st.MigrationAvailable || st.PlaintextEntries != 2 {
		t.Fatal(st)
	}
	r, e := control.MigrateToEncrypted()
	if e != nil {
		t.Fatal(e)
	}
	if r.Migrated != 2 || r.Total != 2 || control.Mode() != Encrypted {
		t.Fatal(r)
	}
	for _, name := range []string{PlaintextFile, WipingFile, MigrationBackupFile} {
		if _, e = os.Stat(filepath.Join(dir, name)); !os.IsNotExist(e) {
			t.Fatal("plaintext/backup residue", name)
		}
	}
	v, ok, e := cache.Get("conn-a")
	if e != nil || !ok || v != "pw-one" {
		t.Fatal(e)
	}
	if _, e = control.MigrateToEncrypted(); e == nil {
		t.Fatal("second migration accepted")
	}
	if _, e = control.ResetStore(); e == nil {
		t.Fatal("readable store reset")
	}
}
func TestRuntimeMigrationConflictAndReadbackFailureRetainPlaintext(t *testing.T) {
	dir := t.TempDir()
	plain := NewFileStore(dir)
	plain.Put("a", "old")
	before, _ := os.ReadFile(filepath.Join(dir, PlaintextFile))
	var key MasterKey
	key[0] = 7
	conflict, _ := Seal(key, map[string]string{"a": "different"})
	writeAtomic(filepath.Join(dir, EncryptedFile), conflict)
	if _, _, e := MigrateFiles(dir, key); e == nil {
		t.Fatal("conflict accepted")
	}
	got, _ := os.ReadFile(filepath.Join(dir, PlaintextFile))
	if !bytes.Equal(got, before) {
		t.Fatal("conflict changed plaintext")
	}
	same, _ := Seal(key, map[string]string{"a": "old", "other": "keep"})
	writeAtomic(filepath.Join(dir, EncryptedFile), same)
	_, _, e := migrateFilesWith(dir, key, func(string, MasterKey) (map[string]string, bool, error) { return map[string]string{}, true, nil })
	if e == nil {
		t.Fatal("bad readback accepted")
	}
	got, _ = os.ReadFile(filepath.Join(dir, PlaintextFile))
	if !bytes.Equal(got, before) {
		t.Fatal("failed verification retired plaintext")
	}
	enc, _ := os.ReadFile(filepath.Join(dir, EncryptedFile))
	back, e := Unseal(key, enc)
	if e != nil || back["a"] != "old" || back["other"] != "keep" {
		t.Fatal("previous encrypted store not restored", e)
	}
	m, n, e := MigrateFiles(dir, key)
	if e != nil || m != 1 || n != 2 {
		t.Fatal(m, n, e)
	}
}
func TestRuntimeResidueSweepAndReset(t *testing.T) {
	dir := t.TempDir()
	var key MasterKey
	raw, _ := Seal(key, map[string]string{"a": "v"})
	writeAtomic(filepath.Join(dir, EncryptedFile), raw)
	os.WriteFile(filepath.Join(dir, PlaintextFile), make([]byte, 64), 0600)
	os.WriteFile(filepath.Join(dir, WipingFile), []byte("private residue"), 0600)
	if !SweepPlaintextResidue(dir) {
		t.Fatal("residue not cleaned")
	}
	if exists(filepath.Join(dir, PlaintextFile)) || exists(filepath.Join(dir, WipingFile)) {
		t.Fatal("residue retained")
	}
	NewFileStore(dir).Put("a", "real")
	if SweepPlaintextResidue(dir) || !exists(filepath.Join(dir, PlaintextFile)) {
		t.Fatal("real plaintext removed")
	}
	other := t.TempDir()
	os.WriteFile(filepath.Join(other, PlaintextFile), make([]byte, 4), 0600)
	if SweepPlaintextResidue(other) {
		t.Fatal("zero plaintext without ciphertext removed")
	}
	b := fake()
	_, c := Open(dir, Options{Mode: "encrypted", Backend: b})
	aside, e := c.ResetStore()
	if e != nil || aside == "" {
		t.Fatal(e)
	}
	preserved, _ := os.ReadFile(aside)
	if !bytes.Equal(raw, preserved) {
		t.Fatal("reset destroyed orphan")
	}
}
func TestRuntimeLockedMigrationDoesNotTouchFixture(t *testing.T) {
	dir := t.TempDir()
	NewFileStore(dir).Put("a", "v")
	before, _ := os.ReadFile(filepath.Join(dir, PlaintextFile))
	b := fake()
	b.err = errors.New("denied")
	_, c := Open(dir, Options{Mode: "file", Backend: b})
	if _, e := c.MigrateToEncrypted(); e == nil {
		t.Fatal("locked migration fallback")
	}
	after, _ := os.ReadFile(filepath.Join(dir, PlaintextFile))
	if !bytes.Equal(before, after) || exists(filepath.Join(dir, EncryptedFile)) || c.Mode() != Plaintext {
		t.Fatal("locked migration changed state")
	}
}
