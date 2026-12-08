package secrets

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"time"
)

const MigrationBackupFile = "secrets.migrate-backup.enc"
const WipingFile = "secrets.json.wiping"
const PostSwitchVerifyFailed = "secrets were encrypted but the final check failed"

type RuntimeMigrationReport struct {
	Migrated   int    `json:"migrated"`
	Total      int    `json:"total"`
	DurationMS uint64 `json:"duration_ms"`
}

func (c *Control) Mode() Mode { c.mu.RLock(); defer c.mu.RUnlock(); return c.mode }
func (c *Control) ResetStore() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mode != Encrypted {
		return "", conflict("secrets are not in the encrypted store — nothing to reset")
	}
	return NewEncryptedStore(c.dir, c.key).SetAsideUnreadable()
}

// MigrateToEncrypted is the source-equivalent IN-PLACE administrative workflow.
// It retires this Control's plaintext after verification. It is deliberately
// separate from MigrateCopy, which never invokes any retirement or sweep API.
func (c *Control) MigrateToEncrypted() (RuntimeMigrationReport, error) {
	var report RuntimeMigrationReport
	if c.Mode() != Plaintext {
		return report, conflict("secrets are not in the plaintext store — nothing to migrate")
	}
	if !c.migrating.CompareAndSwap(false, true) {
		return report, conflict("a secrets migration is already running")
	}
	defer c.migrating.Store(false)
	started := time.Now()
	if !exists(filepath.Join(c.dir, PlaintextFile)) {
		return report, invalid("no plaintext secrets.json to migrate")
	}
	key, e := c.key.Fetch(true)
	if e != nil {
		return report, e
	}
	c.mu.Lock()
	m, n, e := MigrateFiles(c.dir, key)
	if e != nil {
		c.mu.Unlock()
		return report, e
	}
	enc := NewEncryptedStore(c.dir, c.key)
	c.mode = Encrypted
	c.store = enc
	c.mu.Unlock()
	backup := filepath.Join(c.dir, MigrationBackupFile)
	saved, ok, e := readSealed(backup, key)
	if e != nil {
		return report, e
	}
	if ok {
		for k, v := range saved {
			got, found, e := enc.Get(k)
			if e != nil || !found || got != v {
				return report, errors.New(PostSwitchVerifyFailed + "; plaintext retired, encrypted backup retained")
			}
		}
	}
	_ = os.Remove(backup)
	report = RuntimeMigrationReport{Migrated: m, Total: n, DurationMS: uint64(time.Since(started).Milliseconds())}
	return report, nil
}
func readSealed(path string, key MasterKey) (map[string]string, bool, error) {
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return nil, false, nil
	}
	if e != nil {
		return nil, false, errors.New("encrypted secrets read failed")
	}
	m, e := Unseal(key, b)
	return m, true, e
}
func writeSealed(path string, key MasterKey, m map[string]string) error {
	b, e := Seal(key, m)
	if e != nil {
		return e
	}
	return writeAtomic(path, b)
}

// MigrateFiles is the IN-PLACE file half, for an explicitly authorized admin
// action in its own profile. Do not use on the source of a validation copy.
func MigrateFiles(dir string, key MasterKey) (int, int, error) {
	return migrateFilesWith(dir, key, readSealed)
}
func migrateFilesWith(dir string, key MasterKey, readBack func(string, MasterKey) (map[string]string, bool, error)) (int, int, error) {
	plainPath := filepath.Join(dir, PlaintextFile)
	if !exists(plainPath) {
		return 0, 0, invalid("no plaintext secrets.json to migrate")
	}
	plain, e := readPlain(plainPath)
	if e != nil {
		return 0, 0, e
	}
	target := filepath.Join(dir, EncryptedFile)
	previous, hadPrevious, e := readSealed(target, key)
	if e != nil {
		return 0, 0, e
	}
	merged := make(map[string]string, len(previous)+len(plain))
	for k, v := range previous {
		merged[k] = v
	}
	// The source's BTreeMap reports the first reference in lexical order.
	refs := make([]string, 0, len(plain))
	for k := range plain {
		refs = append(refs, k)
	}
	sort.Strings(refs)
	for _, k := range refs {
		v := plain[k]
		if old, ok := merged[k]; ok && old != v {
			return 0, 0, conflict(fmt.Sprintf("secret '%s' differs between secrets.json and secrets.enc — resolve it before migrating (nothing was changed)", k))
		}
		merged[k] = v
	}
	backup := filepath.Join(dir, MigrationBackupFile)
	if e = writeSealed(backup, key, plain); e != nil {
		return 0, 0, e
	}
	back, ok, e := readSealed(backup, key)
	if e != nil || !ok || !reflect.DeepEqual(back, plain) {
		_ = os.Remove(backup)
		return 0, 0, errors.New("encrypted migration backup did not verify; plaintext retained")
	}
	written := writeSealed(target, key, merged)
	verified := false
	if written == nil {
		back, ok, e = readBack(target, key)
		verified = e == nil && ok
		if verified {
			for k, v := range plain {
				if got, found := back[k]; !found || got != v {
					verified = false
					break
				}
			}
		}
	}
	if !verified {
		if hadPrevious {
			_ = writeSealed(target, key, previous)
		} else {
			_ = os.Remove(target)
		}
		_ = os.Remove(backup)
		return 0, 0, errors.New("secrets migration: encrypted store did not read back — plaintext kept, nothing was changed")
	}
	if e = retirePlaintext(plainPath); e != nil {
		return 0, 0, e
	}
	return len(plain), len(merged), nil
}
func retirePlaintext(path string) error {
	aside := filepath.Join(filepath.Dir(path), WipingFile)
	if e := os.Rename(path, aside); e != nil {
		return errors.New("could not move plaintext aside; plaintext retained, retry migration")
	}
	if e := wipeAndRemove(aside); e != nil {
		slog.Warn("plaintext residue not removed; next start retries", "error", e)
	}
	return nil
}
func wipeAndRemove(path string) error {
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() {
		return errors.New("plaintext residue is not a regular file")
	}
	if st.Size() > 0 {
		f, e := os.OpenFile(path, os.O_WRONLY, 0)
		if e != nil {
			return errors.New("plaintext residue wipe open failed")
		}
		_, e = io.CopyN(f, zeroReader{}, st.Size())
		if e == nil {
			e = f.Sync()
		}
		closeErr := f.Close()
		if e != nil || closeErr != nil {
			return errors.New("plaintext residue wipe failed")
		}
	}
	if e = os.Remove(path); e != nil {
		return errors.New("plaintext residue unlink failed")
	}
	if dir, e := os.Open(filepath.Dir(path)); e == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// SweepPlaintextResidue matches source boot cleanup. It is destructive only to
// the explicit profile's .wiping residue or all-zero plaintext next to .enc.
// Source-preserving MigrateCopy never calls this function.
func SweepPlaintextResidue(dir string) bool {
	cleaned := false
	aside := filepath.Join(dir, WipingFile)
	if exists(aside) {
		if e := wipeAndRemove(aside); e == nil {
			cleaned = true
		} else {
			slog.Warn("plaintext residue cleanup failed", "error", e)
		}
	}
	plain := filepath.Join(dir, PlaintextFile)
	if exists(filepath.Join(dir, EncryptedFile)) {
		if b, e := os.ReadFile(plain); e == nil {
			allZero := true
			for _, v := range b {
				if v != 0 {
					allZero = false
					break
				}
			}
			clear(b)
			if allZero {
				if e = os.Remove(plain); e == nil {
					cleaned = true
				} else {
					slog.Warn("zero plaintext residue removal failed", "error", e)
				}
			}
		}
	}
	return cleaned
}
