package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"otto/internal/secrets"
	"otto/internal/secretshttp"
	"otto/internal/state"
)

func ownedStateDirectory(ctx context.Context, store *state.Store) (string, error) {
	rows, err := store.Reader.QueryContext(ctx, "PRAGMA database_list")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var seq int
		var name, path string
		if err = rows.Scan(&seq, &name, &path); err != nil {
			return "", err
		}
		if name == "main" && path != "" {
			return filepath.Dir(path), nil
		}
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	return "", errors.New("daemon: owned SQLite file path is required")
}

// Development isolation deliberately differs from the source native-store
// default: all changes target this profile's encrypted file. Existing source
// Keychain references are read-only compatibility inputs. The shared master key
// provider reads or Add-if-absent creates the master; it never overwrites it.
func ownedCredentials(dir string) secrets.SecretStore {
	store, _ := ownedCredentialBundle(dir)
	return store
}

// The facade identity is stable across confirmed administration. The selected
// Control is retained rather than reopened, and legacy fallback stays read-only.
func ownedCredentialBundle(dir string) (secrets.SecretStore, secretshttp.ManagedStore) {
	legacy := &secrets.KeychainStore{Backend: secrets.NewNativeBackend()}
	return ownedCredentialBundleWithOptions(dir, secrets.Options{Mode: "encrypted"}, legacy)
}
func ownedCredentialBundleWithOptions(dir string, options secrets.Options, legacy secrets.SecretStore) (secrets.SecretStore, secretshttp.ManagedStore) {
	inner, control := secrets.Open(dir, options)
	return wrapOwnedCredentialBundle(inner, control, legacy)
}
func wrapOwnedCredentialBundle(inner secrets.SecretStore, control *secrets.Control, legacy secrets.SecretStore) (secrets.SecretStore, secretshttp.ManagedStore) {
	// The production source path has one 60-second cache over Control. Only
	// explicit compatibility callers retain a cached legacy reader and tombstones.
	if legacy == nil {
		inner = control
	}
	profile := &profileCredentials{owned: inner, legacy: legacy}
	if legacy != nil {
		profile.deleted = map[string]bool{}
	}
	facade := &ownedCredentialFacade{profile: profile, cache: secrets.NewCache(profile, 60*time.Second)}
	return facade, &ownedCredentialAdmin{owner: facade, control: control}
}

type ownedCredentialFacade struct {
	mu      sync.RWMutex
	profile *profileCredentials
	cache   *secrets.Cache
}

func (s *ownedCredentialFacade) Get(key string) (string, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cache.Get(key)
}
func (s *ownedCredentialFacade) Put(key, value string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cache.Put(key, value)
}
func (s *ownedCredentialFacade) Delete(key string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cache.Delete(key)
}

type ownedCredentialAdmin struct {
	owner     *ownedCredentialFacade
	control   *secrets.Control
	migrating atomic.Bool
}

func (c *ownedCredentialAdmin) Status() secrets.Status {
	status := c.control.Status()
	status.Migrating = status.Migrating || c.migrating.Load()
	return status
}
func (c *ownedCredentialAdmin) change(operation func() error) error {
	c.owner.mu.Lock()
	defer c.owner.mu.Unlock()
	// Failed administration may already have switched mode or changed files.
	// Refresh both cache layers on every outcome. In-flight cache fills hold the
	// facade read lock, so none can republish after this replacement boundary.
	defer func() {
		c.owner.profile.mu.Lock()
		if c.owner.profile.legacy == nil {
			c.owner.profile.owned = c.control
		} else {
			c.owner.profile.owned = secrets.NewCache(c.control, 60*time.Second)
		}
		c.owner.profile.mu.Unlock()
		c.owner.cache = secrets.NewCache(c.owner.profile, 60*time.Second)
	}()
	return operation()
}

type credentialMigrationBusy struct{}

func (credentialMigrationBusy) Error() string { return "secrets migration already running" }
func (credentialMigrationBusy) Unwrap() error { return secrets.ErrConflict }
func (c *ownedCredentialAdmin) MigrateToEncrypted() (report secrets.RuntimeMigrationReport, err error) {
	// Source routes invoke Control directly: key fetch precedes its store write
	// lock, and the outer source cache keeps its ordinary TTL across admin calls.
	if c.owner.profile.legacy == nil {
		return c.control.MigrateToEncrypted()
	}

	// Match Control's mode-first then reservation ordering before waiting for an
	// admitted credential read to finish. A second migration must not queue and
	// later turn into the different already-encrypted diagnostic.
	if c.control.Mode() != secrets.Plaintext {
		return c.control.MigrateToEncrypted()
	}
	if !c.migrating.CompareAndSwap(false, true) {
		return report, credentialMigrationBusy{}
	}
	defer c.migrating.Store(false)
	err = c.change(func() error { var e error; report, e = c.control.MigrateToEncrypted(); return e })
	return
}
func (c *ownedCredentialAdmin) ResetStore() (aside string, err error) {
	if c.owner.profile.legacy == nil {
		return c.control.ResetStore()
	}

	err = c.change(func() error { var e error; aside, e = c.control.ResetStore(); return e })
	return
}

type profileCredentials struct {
	mu            sync.Mutex
	owned, legacy secrets.SecretStore
	deleted       map[string]bool
}

func (s *profileCredentials) Get(key string) (string, bool, error) {
	s.mu.Lock()
	// Control supplies source read-side concurrency and its own write exclusion.
	if s.legacy == nil {
		owned := s.owned
		s.mu.Unlock()
		return owned.Get(key)
	}
	defer s.mu.Unlock()
	v, ok, e := s.owned.Get(key)
	if e != nil || ok {
		return v, ok, e
	}
	if s.deleted[key] {
		return "", false, nil
	}
	if s.legacy == nil {
		return "", false, nil
	}
	return s.legacy.Get(key)
}
func (s *profileCredentials) Put(key, value string) error {
	s.mu.Lock()
	// Control supplies source read-side concurrency and its own write exclusion.
	if s.legacy == nil {
		owned := s.owned
		s.mu.Unlock()
		return owned.Put(key, value)
	}
	defer s.mu.Unlock()
	if e := s.owned.Put(key, value); e != nil {
		return e
	}
	delete(s.deleted, key)
	return nil
}
func (s *profileCredentials) Delete(key string) error {
	s.mu.Lock()
	// Control supplies source read-side concurrency and its own write exclusion.
	if s.legacy == nil {
		owned := s.owned
		s.mu.Unlock()
		return owned.Delete(key)
	}
	defer s.mu.Unlock()
	if e := s.owned.Delete(key); e != nil {
		return e
	}
	if s.deleted == nil {
		s.deleted = map[string]bool{}
	}
	s.deleted[key] = true
	return nil
}
