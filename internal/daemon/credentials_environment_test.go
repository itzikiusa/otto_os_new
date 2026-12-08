package daemon

import (
	"os"
	"otto/internal/secrets"
	"path/filepath"
	"testing"
)

func TestOwnedCredentialsCapturedFileOptInNeverCallsKeychain(t *testing.T) {
	backend := credentialNoKeychainBackend{}
	dir := t.TempDir()
	env := []string{"OTTO_SECRETS=file", "OTTO_SECRETS_ALLOW_PLAINTEXT=1"}
	store, control := ownedCredentialBundleFromEnvironmentWithBackend(dir, env, backend)
	if mode := control.Status().Mode; mode != secrets.Plaintext {
		t.Fatal("captured file opt-in ignored", mode)
	}
	if err := store.Put("private-new-ref", "private-value"); err != nil {
		t.Fatal(err)
	}
	if v, found, err := store.Get("private-new-ref"); err != nil || !found || v != "private-value" {
		t.Fatal(found, err)
	}
	if _, found, err := store.Get("private-missing-ref"); err != nil || found {
		t.Fatal(found, err)
	}

	if _, err := os.Stat(filepath.Join(dir, secrets.PlaintextFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, secrets.EncryptedFile)); !os.IsNotExist(err) {
		t.Fatal("encrypted store created", err)
	}
}
func TestOwnedCredentialsEnvironmentPreservesSourceDefaultAndStaleEncryptedSelection(t *testing.T) {
	for _, tc := range []struct {
		env  []string
		want secrets.Mode
	}{
		{[]string{}, secrets.Keychain},
		{[]string{"OTTO_SECRETS=encrypted"}, secrets.Encrypted},
		{[]string{"OTTO_SECRETS=file", "OTTO_SECRETS_ALLOW_PLAINTEXT=1"}, secrets.Encrypted},
	} {
		dir := t.TempDir()
		if len(tc.env) == 2 {
			if err := os.WriteFile(filepath.Join(dir, secrets.EncryptedFile), []byte("existing-private-generation"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		_, control := ownedCredentialBundleFromEnvironmentWithBackend(dir, tc.env, &credentialMemoryBackend{values: map[string]string{}})
		if control.Status().Mode != tc.want {
			t.Fatal("source default/existing encrypted selection changed", tc.env, control.Status().Mode)
		}
	}
}

type credentialNoKeychainBackend struct{}

func (credentialNoKeychainBackend) Get(string, string) (string, bool, error) {
	panic("explicit file mode reached Keychain Get")
}
func (credentialNoKeychainBackend) Add(string, string, string) (bool, error) {
	panic("explicit file mode reached Keychain Add")
}
func (credentialNoKeychainBackend) Set(string, string, string) error {
	panic("explicit file mode reached Keychain Set")
}
func (credentialNoKeychainBackend) Delete(string, string) error {
	panic("explicit file mode reached Keychain Delete")
}
