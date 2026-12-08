package daemon

import (
	"errors"
	"os"
	"otto/internal/secrets"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type credentialFixture struct {
	value               string
	found               bool
	err                 error
	gets, puts, deletes int
}

func (s *credentialFixture) Get(string) (string, bool, error) {
	s.gets++
	return s.value, s.found, s.err
}
func (s *credentialFixture) Put(_ string, v string) error {
	s.puts++
	s.value = v
	s.found = true
	return s.err
}
func (s *credentialFixture) Delete(string) error { s.deletes++; s.found = false; return s.err }

func TestOwnedCredentialCompatibilityNeverMutatesLegacyAndFailsClosed(t *testing.T) {
	owned := &credentialFixture{}
	legacy := &credentialFixture{value: "old", found: true}
	s := &profileCredentials{owned: owned, legacy: legacy}
	v, ok, e := s.Get("ref")
	if e != nil || !ok || v != "old" {
		t.Fatal(v, ok, e)
	}
	owned.err = errors.New("locked")
	_, _, e = s.Get("ref")
	if e == nil || legacy.gets != 1 {
		t.Fatal("owned failure fell back to original Keychain", e, legacy.gets)
	}
	owned.err = nil
	if e = s.Put("ref", "new"); e != nil {
		t.Fatal(e)
	}
	v, ok, e = s.Get("ref")
	if e != nil || !ok || v != "new" {
		t.Fatal(v, ok, e)
	}
	if e = s.Delete("ref"); e != nil {
		t.Fatal(e)
	}
	_, ok, e = s.Get("ref")
	if e != nil || ok {
		t.Fatal("deleted reference resurrected from legacy", ok, e)
	}
	if legacy.puts != 0 || legacy.deletes != 0 || legacy.value != "old" {
		t.Fatal("source Keychain modified")
	}
}

type credentialMemoryBackend struct {
	mu     sync.Mutex
	values map[string]string
}

func (b *credentialMemoryBackend) Get(service, key string) (string, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.values[service+":"+key]
	return v, ok, nil
}
func (b *credentialMemoryBackend) Add(service, key, value string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	k := service + ":" + key
	if _, ok := b.values[k]; ok {
		return false, nil
	}
	b.values[k] = value
	return true, nil
}
func (b *credentialMemoryBackend) Set(service, key, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.values[service+":"+key] = value
	return nil
}
func (b *credentialMemoryBackend) Delete(service, key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.values, service+":"+key)
	return nil
}
func TestOwnedCredentialBundleActualResetDropsBothCacheLayers(t *testing.T) {
	dir := t.TempDir()
	backend := &credentialMemoryBackend{values: map[string]string{}}
	legacy := &credentialFixture{}
	store, control := ownedCredentialBundleWithOptions(dir, secrets.Options{Mode: "encrypted", Backend: backend}, legacy)
	if e := store.Put("owned-fixture", "before-reset"); e != nil {
		t.Fatal(e)
	}
	if v, ok, e := store.Get("owned-fixture"); e != nil || !ok || v != "before-reset" {
		t.Fatal("private cache did not warm", e)
	}
	if e := os.WriteFile(filepath.Join(dir, secrets.EncryptedFile), []byte("private-corrupted-fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	aside, e := control.ResetStore()
	if e != nil || aside == "" {
		t.Fatal(aside, e)
	}
	if _, e = os.Stat(aside); e != nil {
		t.Fatal("unreadable fixture was not retained", e)
	}
	if _, ok, e := store.Get("owned-fixture"); e != nil || ok {
		t.Fatal("stale secret survived actual reset", e)
	}
	if e = store.Put("fresh-fixture", "after-reset"); e != nil {
		t.Fatal(e)
	}
	if v, ok, e := store.Get("fresh-fixture"); e != nil || !ok || v != "after-reset" {
		t.Fatal("selected store did not remain writable", e)
	}
	if legacy.puts != 0 || legacy.deletes != 0 {
		t.Fatal("compatibility source modified")
	}
}
func TestOwnedCredentialBundleActualMigrationDropsNegativeCaches(t *testing.T) {
	dir := t.TempDir()
	backend := &credentialMemoryBackend{values: map[string]string{}}
	legacy := &credentialFixture{}
	store, control := ownedCredentialBundleWithOptions(dir, secrets.Options{Mode: "file", Backend: backend}, legacy)
	if e := store.Put("owned-fixture", "existing"); e != nil {
		t.Fatal(e)
	}
	if _, ok, e := store.Get("late-fixture"); e != nil || ok {
		t.Fatal(e)
	}
	// An actual private-file writer supplies a new entry after both negative
	// caches warmed. Migration reads the source file and must expose the entry.
	if e := secrets.NewFileStore(dir).Put("late-fixture", "new-entry"); e != nil {
		t.Fatal(e)
	}
	report, e := control.MigrateToEncrypted()
	if e != nil || report.Migrated != 2 || report.Total != 2 {
		t.Fatal(report, e)
	}
	if control.Status().Mode != secrets.Encrypted {
		t.Fatal("retained actual control did not switch")
	}
	if v, ok, e := store.Get("late-fixture"); e != nil || !ok || v != "new-entry" {
		t.Fatal("negative cache survived migration", e)
	}
	if _, e = os.Stat(filepath.Join(dir, secrets.PlaintextFile)); !os.IsNotExist(e) {
		t.Fatal("owned plaintext not retired", e)
	}
	if legacy.puts != 0 || legacy.deletes != 0 {
		t.Fatal("compatibility source modified")
	}
}

type credentialBlockingLegacy struct {
	mu               sync.Mutex
	value            string
	once             sync.Once
	entered, release chan struct{}
}

func (s *credentialBlockingLegacy) Get(string) (string, bool, error) {
	s.mu.Lock()
	v := s.value
	s.mu.Unlock()
	s.once.Do(func() { close(s.entered); <-s.release })
	return v, true, nil
}
func (s *credentialBlockingLegacy) Put(string, string) error {
	return errors.New("compatibility fixture is read-only")
}
func (s *credentialBlockingLegacy) Delete(string) error {
	return errors.New("compatibility fixture is read-only")
}
func TestOwnedCredentialBundleJoinsActualGetBeforeResetOrMigration(t *testing.T) {
	for _, mode := range []string{"encrypted", "file"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			backend := &credentialMemoryBackend{values: map[string]string{}}
			legacy := &credentialBlockingLegacy{value: "before-admin", entered: make(chan struct{}), release: make(chan struct{})}
			var release sync.Once
			unblock := func() { release.Do(func() { close(legacy.release) }) }
			defer unblock()
			store, control := ownedCredentialBundleWithOptions(dir, secrets.Options{Mode: mode, Backend: backend}, legacy)
			if e := store.Put("owned-fixture", "owned-value"); e != nil {
				t.Fatal(e)
			}
			read := make(chan error, 1)
			go func() {
				v, ok, e := store.Get("held-legacy")
				if e == nil && (!ok || v != "before-admin") {
					e = errors.New("in-flight fixture result changed")
				}
				read <- e
			}()
			select {
			case <-legacy.entered:
			case <-time.After(time.Second):
				t.Fatal("actual Get did not reach legacy fixture")
			}
			if mode == "encrypted" {
				if e := os.WriteFile(filepath.Join(dir, secrets.EncryptedFile), []byte("owned-unreadable-fixture"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			changed := make(chan error, 1)
			go func() {
				if mode == "file" {
					_, e := control.MigrateToEncrypted()
					changed <- e
				} else {
					_, e := control.ResetStore()
					changed <- e
				}
			}()
			select {
			case e := <-changed:
				t.Fatal("admin crossed admitted Get", e)
			case <-time.After(20 * time.Millisecond):
			}
			legacy.mu.Lock()
			legacy.value = "after-admin"
			legacy.mu.Unlock()
			unblock()
			select {
			case e := <-read:
				if e != nil {
					t.Fatal(e)
				}
			case <-time.After(time.Second):
				t.Fatal("Get not joined")
			}
			select {
			case e := <-changed:
				if e != nil {
					t.Fatal(e)
				}
			case <-time.After(time.Second):
				t.Fatal("actual admin did not complete")
			}
			if v, ok, e := store.Get("held-legacy"); e != nil || !ok || v != "after-admin" {
				t.Fatal("old admitted cache fill escaped invalidation", e)
			}
		})
	}
}
func TestOwnedCredentialBundleInvalidatesAfterAnOperationErrorFollowingActualSwitch(t *testing.T) {
	dir := t.TempDir()
	backend := &credentialMemoryBackend{values: map[string]string{}}
	legacy := &credentialFixture{}
	store, control := ownedCredentialBundleWithOptions(dir, secrets.Options{Mode: "file", Backend: backend}, legacy)
	if e := store.Put("existing-fixture", "value"); e != nil {
		t.Fatal(e)
	}
	if _, ok, e := store.Get("late-fixture"); e != nil || ok {
		t.Fatal(e)
	}
	if e := secrets.NewFileStore(dir).Put("late-fixture", "fresh"); e != nil {
		t.Fatal(e)
	}
	admin := control.(*ownedCredentialAdmin)
	failure := errors.New("private post-switch failure")
	e := admin.change(func() error {
		if _, e := admin.control.MigrateToEncrypted(); e != nil {
			return e
		}
		return failure
	})
	if !errors.Is(e, failure) || control.Status().Mode != secrets.Encrypted {
		t.Fatal("actual switch/error fixture", e)
	}
	if v, ok, e := store.Get("late-fixture"); e != nil || !ok || v != "fresh" {
		t.Fatal("error path retained stale cache after actual switch", e)
	}
}

func TestOwnedCredentialBundleConcurrentMigrationKeepsSourcePromptConflict(t *testing.T) {
	dir := t.TempDir()
	backend := &credentialMemoryBackend{values: map[string]string{}}
	legacy := &credentialBlockingLegacy{value: "fixture", entered: make(chan struct{}), release: make(chan struct{})}
	var release sync.Once
	unblock := func() { release.Do(func() { close(legacy.release) }) }
	defer unblock()
	store, control := ownedCredentialBundleWithOptions(dir, secrets.Options{Mode: "file", Backend: backend}, legacy)
	admin := control.(*ownedCredentialAdmin)
	if e := store.Put("owned-fixture", "value"); e != nil {
		t.Fatal(e)
	}
	read := make(chan error, 1)
	go func() { _, _, e := store.Get("held-legacy"); read <- e }()
	select {
	case <-legacy.entered:
	case <-time.After(time.Second):
		t.Fatal("actual admitted Get did not block")
	}
	first := make(chan error, 1)
	go func() { _, e := control.MigrateToEncrypted(); first <- e }()
	deadline := time.Now().Add(time.Second)
	waiting := false
	for time.Now().Before(deadline) {
		if !admin.owner.mu.TryRLock() {
			waiting = true
			break
		}
		admin.owner.mu.RUnlock()
		time.Sleep(time.Millisecond)
	}
	if !waiting {
		t.Fatal("first migration did not reserve facade writer")
	}
	statusWhileReserved := control.Status()
	second := make(chan error, 1)
	go func() { _, e := control.MigrateToEncrypted(); second <- e }()
	var secondErr error
	prompt := false
	select {
	case secondErr = <-second:
		prompt = true
	case <-time.After(200 * time.Millisecond):
	}
	unblock()
	if e := <-read; e != nil {
		t.Fatal(e)
	}
	if e := <-first; e != nil {
		t.Fatal(e)
	}
	if !prompt {
		secondErr = <-second
	}
	if !statusWhileReserved.Migrating {
		t.Error("source active migration absent from status while admitted read drains")
	}
	if !prompt || secondErr == nil || secondErr.Error() != "secrets migration already running" || !errors.Is(secondErr, secrets.ErrConflict) {
		t.Fatalf("source simultaneous migration conflict prompt=%v error=%v", prompt, secondErr)
	}
	_, direct := admin.control.MigrateToEncrypted()
	_, wrapped := control.MigrateToEncrypted()
	if direct == nil || wrapped == nil || direct.Error() != wrapped.Error() {
		t.Fatal("mode-first check changed", direct, wrapped)
	}
}
