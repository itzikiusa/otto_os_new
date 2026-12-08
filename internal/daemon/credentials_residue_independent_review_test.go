package daemon

import (
	"os"
	"otto/internal/secrets"
	"path/filepath"
	"testing"
)

func TestIndependentCapturedCredentialsSweepResidueBeforeMode(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, secrets.EncryptedFile), []byte("private-existing-encrypted-generation"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, secrets.PlaintextFile), make([]byte, 64), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, secrets.WipingFile), []byte("private-interrupted-wipe"), 0600); err != nil {
		t.Fatal(err)
	}
	_, control := ownedCredentialBundleFromEnvironmentWithBackend(dir, []string{"OTTO_SECRETS=file", "OTTO_SECRETS_ALLOW_PLAINTEXT=1"}, credentialNoKeychainBackend{})
	// Constructor and mode/status are lazy. This assertion cannot consult native credentials.
	if control.Status().Mode != secrets.Encrypted {
		t.Fatal("zeroed plaintext residue incorrectly selected plaintext instead of source encrypted recovery")
	}
	for _, name := range []string{secrets.PlaintextFile, secrets.WipingFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("source interrupted plaintext residue retained: %s: %v", name, err)
		}
	}
}
