package daemon

import (
	"fmt"
	"otto/internal/secrets"
	"strings"
	"sync"
	"testing"
	"time"
)

type sourceHeldMasterKeyBackend struct {
	credentialNoKeychainBackend
	entered, release chan struct{}
}

func (b *sourceHeldMasterKeyBackend) Get(service, account string) (string, bool, error) {
	if service != secrets.ServiceName || account != secrets.MasterKeyAccount {
		panic("unexpected nonmaster Keychain read")
	}
	close(b.entered)
	<-b.release
	return strings.Repeat("00", 32), true, nil
}
func TestCapturedSourceCachedPlainReadsContinueDuringMigrationKeyFetch(t *testing.T) {
	backend := &sourceHeldMasterKeyBackend{entered: make(chan struct{}), release: make(chan struct{})}
	store, admin := ownedCredentialBundleFromEnvironmentWithBackend(t.TempDir(), []string{"OTTO_SECRETS=file", "OTTO_SECRETS_ALLOW_PLAINTEXT=1"}, backend)
	if err := store.Put("plain-source-ref", "private-plain-value"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.Get("plain-source-ref"); err != nil || !found {
		t.Fatal(found, err)
	}
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(backend.release) }) }
	migrationDone := make(chan struct{})
	var migrationErr error
	go func() { _, migrationErr = admin.MigrateToEncrypted(); close(migrationDone) }()
	defer func() { unblock(); <-migrationDone }()
	select {
	case <-backend.entered:
	case <-time.After(time.Second):
		t.Fatal("private master-key barrier not entered")
	}
	readDone := make(chan struct{})
	var readErr error
	go func() {
		v, found, err := store.Get("plain-source-ref")
		if err != nil {
			readErr = err
		} else if !found || v != "private-plain-value" {
			readErr = fmt.Errorf("cached source value missing")
		}
		close(readDone)
	}()
	defer func() { unblock(); <-readDone }()
	select {
	case <-readDone:
		if readErr != nil {
			t.Error(readErr)
		}
	case <-time.After(time.Second):
		t.Error("source cached/plain read blocked by pre-commit Keychain fetch")
	}
	unblock()
	<-migrationDone
	if migrationErr != nil {
		t.Error(migrationErr)
	}
}
