package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"otto/internal/adoptionqualify"
	"otto/internal/secrets"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
)

type InactiveCredentialAssessment struct {
	FormatVersion               int    `json:"format_version"`
	Generation                  string `json:"generation"`
	DatabaseSHA256              string `json:"database_sha256"`
	EncryptedSHA256             string `json:"encrypted_sha256"`
	Mode                        string `json:"normal_credential_mode"`
	NormalDefaultConstructor    bool   `json:"normal_default_constructor"`
	References                  int    `json:"referenced_secrets"`
	Resolved                    int    `json:"resolved_secrets"`
	Accounts                    int    `json:"existing_accounts"`
	DirectOccurrences           int    `json:"direct_reference_occurrences"`
	EmbeddedOccurrences         int    `json:"embedded_reference_occurrences"`
	EncryptedEntries            int    `json:"encrypted_entries"`
	ReferenceScope              string `json:"reference_scope"`
	ReferenceSetSHA256          string `json:"reference_set_sha256"`
	Runtime                     bool   `json:"runtime_started"`
	Outward                     bool   `json:"outward_effects"`
	FinalFreshness              bool   `json:"final_freshness_verified"`
	ActualPasswordLoginVerified bool   `json:"actual_password_login_verified"`
}

var errInactiveCredentialAssessment = errors.New("inactive credential copy could not be verified")

// assessmentMasterReader forwards only the one normal master-key read. The
// native backend never receives per-secret references or write operations.
type assessmentMasterReader struct {
	backend secrets.Backend
	mu      sync.Mutex
	value   string
	read    bool
}

func (b *assessmentMasterReader) Get(service, account string) (string, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if service != secrets.ServiceName || account != secrets.MasterKeyAccount {
		return "", false, errInactiveCredentialAssessment
	}
	if b.read {
		return b.value, b.value != "", nil
	}
	b.read = true
	v, ok, e := b.backend.Get(service, account)
	if e != nil {
		return "", false, errInactiveCredentialAssessment
	}
	if !ok {
		return "", false, nil
	}
	b.value = v
	return v, true, nil
}
func (*assessmentMasterReader) Add(string, string, string) (bool, error) {
	return false, errInactiveCredentialAssessment
}
func (*assessmentMasterReader) Set(string, string, string) error {
	return errInactiveCredentialAssessment
}
func (*assessmentMasterReader) Delete(string, string) error { return errInactiveCredentialAssessment }
func (b *assessmentMasterReader) key() (secrets.MasterKey, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var k secrets.MasterKey
	raw, e := hex.DecodeString(strings.TrimSpace(b.value))
	defer clear(raw)
	if e != nil || len(raw) != len(k) {
		return k, errInactiveCredentialAssessment
	}
	copy(k[:], raw)
	return k, nil
}
func (b *assessmentMasterReader) forget() { b.mu.Lock(); b.value = ""; b.mu.Unlock() }

// The caller supplies an owned, inactive NEW copy. A Snapshot is checked before
// discovering its directory; zero-value snapshots cannot authorize path access.
// No app, migration runner, account login, or background service is constructed.
func AssessInactiveCredentials(ctx context.Context, snapshot *adoptionqualify.Snapshot, backend secrets.Backend) (InactiveCredentialAssessment, error) {
	var report InactiveCredentialAssessment
	if ctx == nil || snapshot == nil || backend == nil {
		return report, errInactiveCredentialAssessment
	}
	err := snapshot.WithReadOnly(ctx, func(db *sql.DB) error {
		refs, direct, embedded, e := adoptionqualify.CollectSecretReferences(ctx, db)
		if e != nil {
			return errInactiveCredentialAssessment
		}
		var accounts int
		if e = db.QueryRowContext(ctx, "SELECT count(*) FROM users").Scan(&accounts); e != nil {
			return errInactiveCredentialAssessment
		}
		dir := snapshot.ProfileDirectory()
		dirInfo, e := os.Lstat(dir)
		if e != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
			return errInactiveCredentialAssessment
		}
		if e = assessmentNoResidue(dir); e != nil {
			return e
		}
		path := filepath.Join(dir, secrets.EncryptedFile)
		fd, e := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if e != nil {
			return errInactiveCredentialAssessment
		}
		file := os.NewFile(uintptr(fd), "inactive encrypted credentials")
		defer file.Close()
		before, e := file.Stat()
		if e != nil || !before.Mode().IsRegular() || before.Size() > 64<<20 {
			return errInactiveCredentialAssessment
		}
		raw, e := io.ReadAll(io.LimitReader(file, (64<<20)+1))
		if e != nil || len(raw) > 64<<20 {
			return errInactiveCredentialAssessment
		}
		defer clear(raw)
		if !bytes.HasPrefix(raw, []byte("OTTOSEC1")) {
			return errInactiveCredentialAssessment
		}
		reader := &assessmentMasterReader{backend: backend}
		defer reader.forget()
		normal, control := ownedCredentialBundleFromEnvironmentWithBackend(dir, []string{}, reader)
		if control.Status().Mode != secrets.Encrypted {
			return errInactiveCredentialAssessment
		}
		// A missing-name lookup still exercises the actual normal encrypted accessor,
		// including native master loading and authenticated OTTOSEC1 decryption.
		if _, _, e = normal.Get("otto.inactive-copy-assessment-probe"); e != nil {
			return errInactiveCredentialAssessment
		}
		key, e := reader.key()
		if e != nil {
			return e
		}
		defer clear(key[:])
		values, e := secrets.Unseal(key, raw)
		if e != nil {
			return errInactiveCredentialAssessment
		}
		defer func() {
			for ref := range values {
				delete(values, ref)
			}
		}()
		union := make(map[string]struct{}, len(values)+len(refs))
		for ref := range values {
			union[ref] = struct{}{}
		}
		for _, ref := range refs {
			union[ref] = struct{}{}
		}
		ordered := make([]string, 0, len(union))
		for ref := range union {
			ordered = append(ordered, ref)
		}
		sort.Strings(ordered)
		for _, ref := range ordered {
			if e = ctx.Err(); e != nil {
				return e
			}
			expected, required := values[ref]
			if !required {
				return errInactiveCredentialAssessment
			}
			actual, ok, getErr := normal.Get(ref)
			if getErr != nil || !ok || actual != expected {
				return errInactiveCredentialAssessment
			}
		}
		// Recheck both the retained descriptor and its namespace, including residue,
		// before any report can escape. Snapshot also rechecks its DB after callback.
		if e = assessmentNoResidue(dir); e != nil {
			return e
		}
		afterDir, e := os.Lstat(dir)
		if e != nil || !os.SameFile(dirInfo, afterDir) {
			return errInactiveCredentialAssessment
		}
		named, e := os.Lstat(path)
		if e != nil || !os.SameFile(before, named) || !named.Mode().IsRegular() {
			return errInactiveCredentialAssessment
		}
		if _, e = file.Seek(0, io.SeekStart); e != nil {
			return errInactiveCredentialAssessment
		}
		final, e := io.ReadAll(io.LimitReader(file, (64<<20)+1))
		if e != nil {
			return errInactiveCredentialAssessment
		}
		defer clear(final)
		if !bytes.Equal(raw, final) {
			return errInactiveCredentialAssessment
		}
		finalStat, e := file.Stat()
		if e != nil || before.Mode() != finalStat.Mode() || !before.ModTime().Equal(finalStat.ModTime()) || before.Size() != finalStat.Size() {
			return errInactiveCredentialAssessment
		}
		refJSON, e := json.Marshal(ordered)
		if e != nil {
			return errInactiveCredentialAssessment
		}
		cipherSHA := sha256.Sum256(raw)
		refSHA := sha256.Sum256(refJSON)
		report = InactiveCredentialAssessment{FormatVersion: 1, Generation: snapshot.Generation(), DatabaseSHA256: snapshot.DatabaseSHA256(), EncryptedSHA256: hex.EncodeToString(cipherSHA[:]), Mode: "encrypted", NormalDefaultConstructor: true, References: len(ordered), Resolved: len(ordered), Accounts: accounts, DirectOccurrences: direct, EmbeddedOccurrences: embedded, EncryptedEntries: len(values), ReferenceScope: "unique encrypted-generation entries plus fixed SQL direct and API embedded references; provider files and feature execution excluded", ReferenceSetSHA256: hex.EncodeToString(refSHA[:])}
		return nil
	})
	if err != nil {
		return InactiveCredentialAssessment{}, errInactiveCredentialAssessment
	}
	return report, nil
}
func assessmentNoResidue(dir string) error {
	for _, name := range []string{secrets.PlaintextFile, secrets.WipingFile} {
		_, e := os.Lstat(filepath.Join(dir, name))
		if !os.IsNotExist(e) {
			return errInactiveCredentialAssessment
		}
	}
	return nil
}
