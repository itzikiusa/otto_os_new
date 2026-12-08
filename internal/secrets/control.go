package secrets

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

type Mode string

const (
	Plaintext Mode = "plaintext"
	Encrypted Mode = "encrypted"
	Keychain  Mode = "keychain"
)

type ModeInputs struct {
	Env                                                      string
	AllowPlaintext, Strict, PlaintextExists, EncryptedExists bool
}

func ChooseMode(i ModeInputs) Mode {
	switch i.Env {
	case "encrypted":
		return Encrypted
	case "keychain":
		return Keychain
	case "file":
		if (i.EncryptedExists && !i.PlaintextExists) || (i.Strict && !i.AllowPlaintext && !i.PlaintextExists) {
			return Encrypted
		}
		return Plaintext
	default:
		if i.EncryptedExists {
			return Encrypted
		}
		return Keychain
	}
}

type Options struct {
	Mode                   string
	AllowPlaintext, Strict bool
	Backend                Backend
}
type Control struct {
	dir       string
	key       *MasterKeyCell
	mode      Mode
	store     SecretStore
	mu        sync.RWMutex
	migrating atomic.Bool
}
type Status struct {
	Mode               Mode   `json:"mode"`
	PlaintextFile      bool   `json:"plaintext_file"`
	PlaintextEntries   int    `json:"plaintext_entries"`
	KeyState           string `json:"key_state"`
	MigrationAvailable bool   `json:"migration_available"`
	Migrating          bool   `json:"migrating"`
	BackupPresent      bool   `json:"backup_present"`
}

// Open is lazy: it never calls the native Keychain during construction.
func Open(dir string, o Options) (*Cache, *Control) {
	if o.Backend == nil {
		o.Backend = NewNativeBackend()
	}
	key := NewMasterKeyCell(KeychainMasterKey{Backend: o.Backend}, 8*time.Second, 30*time.Second)
	mode := ChooseMode(ModeInputs{Env: o.Mode, AllowPlaintext: o.AllowPlaintext, Strict: o.Strict, PlaintextExists: exists(filepath.Join(dir, PlaintextFile)), EncryptedExists: exists(filepath.Join(dir, EncryptedFile))})
	c := &Control{dir: dir, key: key, mode: mode}
	switch mode {
	case Plaintext:
		c.store = NewFileStore(dir)
	case Encrypted:
		c.store = NewEncryptedStore(dir, key)
	case Keychain:
		c.store = &KeychainStore{Backend: o.Backend}
	}
	return NewCache(c, 60*time.Second), c
}
func FromEnv(dir string) (*Cache, *Control) {
	SweepPlaintextResidue(dir)
	return Open(dir, OptionsFromLookup(os.LookupEnv))
}
func (c *Control) Get(k string) (string, bool, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.store.Get(k)
}
func (c *Control) Put(k, v string) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.store.Put(k, v)
}
func (c *Control) Delete(k string) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.store.Delete(k)
}
func (c *Control) Status() Status {
	c.mu.RLock()
	defer c.mu.RUnlock()
	plain := exists(filepath.Join(c.dir, PlaintextFile))
	n := 0
	if plain {
		if m, e := readPlain(filepath.Join(c.dir, PlaintextFile)); e == nil {
			n = len(m)
		}
	}
	return Status{Mode: c.mode, PlaintextFile: plain, PlaintextEntries: n, KeyState: c.key.StateLabel(), MigrationAvailable: c.mode == Plaintext && plain,
		Migrating: c.migrating.Load(), BackupPresent: exists(filepath.Join(c.dir, "secrets.migrate-backup.enc"))}
}
