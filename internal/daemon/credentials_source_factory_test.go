package daemon

import (
	"encoding/hex"
	"os"
	"otto/internal/secrets"
	"path/filepath"
	"testing"
	"time"
)

func TestCapturedCredentialsUsePinnedSourceDecisionMatrix(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		plain, enc bool
		want       secrets.Mode
	}{
		{"unset-empty", "", false, false, secrets.Keychain}, {"unknown-empty", "unknown", false, false, secrets.Keychain}, {"unset-plaintext-only", "", true, false, secrets.Keychain},
		{"unset-encrypted", "", false, true, secrets.Encrypted}, {"unknown-encrypted", "unknown", false, true, secrets.Encrypted}, {"explicit-keychain-over-encrypted", "keychain", false, true, secrets.Keychain},
		{"explicit-encrypted", "encrypted", false, false, secrets.Encrypted}, {"file-opt-in", "file", false, false, secrets.Plaintext}, {"stale-file-after-migration", "file", false, true, secrets.Encrypted}, {"legacy-file-and-encrypted", "file", true, true, secrets.Plaintext},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.plain {
				if err := os.WriteFile(filepath.Join(dir, secrets.PlaintextFile), []byte(`{}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.enc {
				if err := os.WriteFile(filepath.Join(dir, secrets.EncryptedFile), []byte("private-existing-generation"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			env := []string{"OTTO_SECRETS_ALLOW_PLAINTEXT=1"}
			if tc.mode != "" {
				env = append(env, "OTTO_SECRETS="+tc.mode)
			}
			_, control := ownedCredentialBundleFromEnvironmentWithBackend(dir, env, credentialNoKeychainBackend{})
			if mode := control.Status().Mode; mode != tc.want {
				t.Fatalf("source mode=%s want%s", mode, tc.want)
			}
		})
	}
}

type sourceCredentialCountingBackend struct {
	credentialMemoryBackend
	gets map[string]int
}

func (b *sourceCredentialCountingBackend) Get(service, key string) (string, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gets[service+":"+key]++
	v, ok := b.values[service+":"+key]
	return v, ok, nil
}
func sourceCredentialBackend() *sourceCredentialCountingBackend {
	return &sourceCredentialCountingBackend{credentialMemoryBackend: credentialMemoryBackend{values: map[string]string{}}, gets: map[string]int{}}
}
func TestCapturedKeychainFactoryUsesSingleBackendAndSourceCache(t *testing.T) {
	b := sourceCredentialBackend()
	ref := "opaque-copied-source-ref"
	b.values[secrets.ServiceName+":"+ref] = "private-synthetic-copied-value"
	store, control := ownedCredentialBundleFromEnvironmentWithBackend(t.TempDir(), []string{"OTTO_SECRETS=keychain"}, b)
	if control.Status().Mode != secrets.Keychain {
		t.Fatal("wrong source store")
	}
	for i := 0; i < 2; i++ {
		if _, found, err := store.Get("missing-source-ref"); err != nil || found {
			t.Fatal(found, err)
		}
	}
	if b.gets[secrets.ServiceName+":missing-source-ref"] != 1 {
		t.Fatal("source Keychain miss repeated across fallback", b.gets)
	}
	if v, found, err := store.Get(ref); err != nil || !found || v != "private-synthetic-copied-value" {
		t.Fatal("copied source reference unusable", found, err)
	}
	if err := store.Put(ref, "private-new-value"); err != nil {
		t.Fatal(err)
	}
	if v, found, err := store.Get(ref); err != nil || !found || v != "private-new-value" {
		t.Fatal("source cache not invalidated", found, err)
	}
	if err := store.Delete(ref); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.Get(ref); err != nil || found {
		t.Fatal("source deletion not visible", found, err)
	}
}
func TestCapturedEncryptedFactoryDoesNotResolveMissingRefsFromKeychain(t *testing.T) {
	dir := t.TempDir()
	b := sourceCredentialBackend()
	var key secrets.MasterKey
	raw, err := secrets.Seal(key, map[string]string{"opaque-copied-encrypted-ref": "private-cipher-value"})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, secrets.EncryptedFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	b.values[secrets.ServiceName+":"+secrets.MasterKeyAccount] = hex.EncodeToString(key[:])
	b.values[secrets.ServiceName+":keychain-only-ref"] = "private-inaccessible-value"
	store, control := ownedCredentialBundleFromEnvironmentWithBackend(dir, []string{}, b)
	if control.Status().Mode != secrets.Encrypted {
		t.Fatal("existing source encrypted generation ignored")
	}
	if v, found, err := store.Get("opaque-copied-encrypted-ref"); err != nil || !found || v != "private-cipher-value" {
		t.Fatal("copied source generation unusable", found, err)
	}
	if _, found, err := store.Get("keychain-only-ref"); err != nil || found {
		t.Fatal("encrypted store crossed source backend boundary", found, err)
	}
	if b.gets[secrets.ServiceName+":keychain-only-ref"] != 0 {
		t.Fatal("encrypted lookup consulted unrelated Keychain item")
	}
}
func TestCapturedSourceFactoryDoesNotRetainLegacyDeletionTombstones(t *testing.T) {
	store, _ := ownedCredentialBundleFromEnvironmentWithBackend(t.TempDir(), []string{"OTTO_SECRETS=file", "OTTO_SECRETS_ALLOW_PLAINTEXT=1"}, credentialNoKeychainBackend{})
	for _, ref := range []string{"one", "two", "three"} {
		if err := store.Delete(ref); err != nil {
			t.Fatal(err)
		}
	}
	facade := store.(*ownedCredentialFacade)
	if len(facade.profile.deleted) != 0 {
		t.Fatal("production source store retained compatibility-only tombstones", len(facade.profile.deleted))
	}
}

type sourceParallelCredentialBackend struct{ entered, release chan struct{} }

func (b *sourceParallelCredentialBackend) Get(_ string, key string) (string, bool, error) {
	if key == "held-source-ref" {
		close(b.entered)
		<-b.release
	}
	return "private-synthetic", true, nil
}
func (*sourceParallelCredentialBackend) Add(string, string, string) (bool, error) {
	panic("unexpected source Add")
}
func (*sourceParallelCredentialBackend) Set(string, string, string) error {
	panic("unexpected source Set")
}
func (*sourceParallelCredentialBackend) Delete(string, string) error {
	panic("unexpected source Delete")
}
func TestCapturedSourceKeychainUnrelatedReadsDoNotSerializeBehindHeldBackend(t *testing.T) {
	b := &sourceParallelCredentialBackend{entered: make(chan struct{}), release: make(chan struct{})}
	store, _ := ownedCredentialBundleFromEnvironmentWithBackend(t.TempDir(), []string{"OTTO_SECRETS=keychain"}, b)
	first, second := make(chan struct{}), make(chan struct{})
	defer func() { close(b.release); <-first; <-second }()
	go func() { store.Get("held-source-ref"); close(first) }()
	<-b.entered
	go func() { store.Get("independent-source-ref"); close(second) }()
	select {
	case <-second:
	case <-time.After(time.Second):
		t.Error("source concurrent Keychain reads serialized through compatibility lock")
	}
}
