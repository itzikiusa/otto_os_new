package daemon

import (
	"os"
	"otto/internal/secrets"
	"path/filepath"
	"testing"
)

func TestCapturedSourceAdminPreservesSourceCacheTTLAndReadableResetProtection(t *testing.T) {
	dir := t.TempDir()
	backend := sourceCredentialBackend()
	store, admin := ownedCredentialBundleFromEnvironmentWithBackend(dir, []string{"OTTO_SECRETS=file", "OTTO_SECRETS_ALLOW_PLAINTEXT=1"}, backend)
	if err := store.Put("initial-ref", "private-initial"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.Get("external-later-ref"); err != nil || found {
		t.Fatal(found, err)
	}
	if err := secrets.NewFileStore(dir).Put("external-later-ref", "private-later"); err != nil {
		t.Fatal(err)
	}
	report, err := admin.MigrateToEncrypted()
	if err != nil || report.Total != 2 || report.Migrated != 2 {
		t.Fatal("private migration failed", report, err)
	}
	control := admin.(*ownedCredentialAdmin).control
	if _, found, err := control.Get("external-later-ref"); err != nil || !found {
		t.Fatal("actual migrated source value missing", found, err)
	}
	// Pinned CachingSecretStore wraps Control; the admin route does not clear it.
	if _, found, err := store.Get("external-later-ref"); err != nil || found {
		t.Error("source cached absence unexpectedly invalidated by migration", found, err)
	}
	if err := store.Put("external-later-ref", "private-write-evicts"); err != nil {
		t.Fatal(err)
	}
	if v, found, err := store.Get("external-later-ref"); err != nil || !found || v != "private-write-evicts" {
		t.Fatal("source put did not evict", found, err)
	}
	if v, found, err := store.Get("initial-ref"); err != nil || !found || v != "private-initial" {
		t.Fatal(found, err)
	}
	if _, err := admin.ResetStore(); err == nil {
		t.Fatal("readable encrypted source generation was reset")
	}
	if err := os.WriteFile(filepath.Join(dir, secrets.EncryptedFile), []byte("private-unreadable-generation"), 0600); err != nil {
		t.Fatal(err)
	}
	aside, err := admin.ResetStore()
	if err != nil || aside == "" {
		t.Fatal("unreadable private source reset failed", err)
	}
	if _, err := os.Stat(aside); err != nil {
		t.Fatal("reset did not preserve unreadable generation", err)
	}
	if _, found, err := control.Get("initial-ref"); err != nil || found {
		t.Fatal("underlying reset retained old generation", found, err)
	}
	if v, found, err := store.Get("initial-ref"); err != nil || !found || v != "private-initial" {
		t.Error("source cached value unexpectedly invalidated by admin reset", found, err)
	}
	if err := store.Delete("initial-ref"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.Get("initial-ref"); err != nil || found {
		t.Fatal("source delete did not evict", found, err)
	}
}
