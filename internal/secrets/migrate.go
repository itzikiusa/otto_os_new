package secrets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

const ValidationMarker = "OTTO_MIGRATION_VALIDATION_ONLY"
const ValidationMarkerContents = `{"validation_only":true,"schedulers_enabled":false,"session_adoption_enabled":false,"resume_enabled":false,"plugin_execution_enabled":false,"outbound_connections_enabled":false,"keychain_access_performed":false}`

type MigrationOptions struct {
	Source, Destination string
	Key                 *MasterKeyCell
}
type MigrationReport struct {
	Migrated                int    `json:"migrated"`
	Verified                int    `json:"verified"`
	SourceSHA256            string `json:"source_sha256"`
	KeychainAccessPerformed bool   `json:"keychain_access_performed"`
}
type migrationManifest struct {
	Source           string           `json:"source"`
	ReadyForAdoption *bool            `json:"ready_for_adoption"`
	Generation       SourceGeneration `json:"secret_source_generation"`
}

func validateDestination(dir string) (migrationManifest, error) {
	var m migrationManifest
	b, e := os.ReadFile(filepath.Join(dir, ValidationMarker))
	if e != nil {
		return m, errors.New("validation-only profile marker required")
	}
	var flags map[string]bool
	if json.Unmarshal(b, &flags) != nil {
		return m, errors.New("validation marker invalid")
	}
	required := map[string]bool{"validation_only": true, "schedulers_enabled": false, "session_adoption_enabled": false, "resume_enabled": false, "plugin_execution_enabled": false, "outbound_connections_enabled": false, "keychain_access_performed": false}
	for k, want := range required {
		v, ok := flags[k]
		if !ok || v != want {
			return m, errors.New("destination is not an inert validation-only profile")
		}
	}
	b, e = os.ReadFile(filepath.Join(dir, "migration-manifest.json"))
	if e != nil || json.Unmarshal(b, &m) != nil {
		return m, errors.New("snapshot manifest required")
	}
	if m.Source == "" || m.ReadyForAdoption == nil || *m.ReadyForAdoption || !m.Generation.valid() {
		return m, errors.New("snapshot manifest generation invalid")
	}
	return m, nil
}
func canonical(path string) (string, error) {
	p, e := filepath.Abs(path)
	if e != nil {
		return "", e
	}
	return filepath.EvalSymlinks(p)
}

// MigrateCopy never writes, renames, wipes, chmods or removes the source. The
// old profile must remain the same snapshot generation for the entire copy.
func MigrateCopy(ctx context.Context, o MigrationOptions) (MigrationReport, error) {
	var report MigrationReport
	if e := ctx.Err(); e != nil {
		return report, e
	}
	if o.Source == "" || o.Destination == "" || o.Key == nil {
		return report, errors.New("explicit source, validation destination and key source required")
	}
	manifest, e := validateDestination(o.Destination)
	if e != nil {
		return report, e
	}
	source, e := canonical(filepath.Dir(o.Source))
	if e != nil {
		return report, errors.New("source profile inaccessible")
	}
	expected, e := canonical(manifest.Source)
	if e != nil || source != expected || filepath.Base(o.Source) != PlaintextFile {
		return report, errors.New("source does not match snapshot manifest")
	}
	dst, e := canonical(o.Destination)
	if e != nil || pathContains(source, dst) || pathContains(dst, source) {
		return report, errors.New("destination must be a separate validation profile")
	}
	for _, name := range []string{PlaintextFile, EncryptedFile} {
		if _, e = os.Lstat(filepath.Join(dst, name)); !os.IsNotExist(e) {
			return report, errors.New("destination already contains secret state; fresh snapshot required")
		}
	}
	before, e := CaptureSourceGeneration(source)
	if e != nil || !sameGeneration(before, manifest.Generation) {
		return report, errors.New("source generation changed; take a fresh snapshot")
	}
	if before.Files[EncryptedFile] != nil || before.Files["secrets.json.wiping"] != nil {
		return report, errors.New("source is not a stable plaintext-only profile")
	}
	f, e := os.Open(o.Source)
	if e != nil {
		return report, errors.New("source plaintext open failed")
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return report, errors.New("source plaintext stat failed")
	}
	sig, e := nativeSignature(st)
	if e != nil || !reflect.DeepEqual(&sig, before.Files[PlaintextFile]) {
		return report, errors.New("source changed while opening")
	}
	if st.Size() > 64<<20 {
		return report, errors.New("source plaintext exceeds migration bound")
	}
	b, e := io.ReadAll(io.LimitReader(f, 64<<20+1))
	if e != nil || len(b) > 64<<20 {
		return report, errors.New("source plaintext read failed")
	}
	defer clear(b)
	plain, e := parsePlain(b)
	if e != nil {
		return report, e
	}
	sum := sha256.Sum256(b)
	report.SourceSHA256 = hex.EncodeToString(sum[:])
	after, e := CaptureSourceGeneration(source)
	if e != nil || !sameGeneration(before, after) {
		return report, errors.New("source generation changed during read")
	}
	if e = ctx.Err(); e != nil {
		return report, e
	}
	key, e := o.Key.Fetch(true)
	report.KeychainAccessPerformed = true
	if e != nil {
		return report, e
	}
	sealed, e := Seal(key, plain)
	if e != nil {
		return report, e
	}
	if e = ctx.Err(); e != nil {
		return report, e
	}
	after, e = CaptureSourceGeneration(source)
	if e != nil || !sameGeneration(before, after) {
		return report, errors.New("source generation changed during Keychain access")
	}
	target := filepath.Join(dst, EncryptedFile)
	if e = writeNewAtomic(target, sealed); e != nil {
		return report, e
	}
	disk, e := os.ReadFile(target)
	if e != nil {
		return report, errors.New("encrypted target read-back failed")
	}
	back, e := Unseal(key, disk)
	if e != nil || !reflect.DeepEqual(plain, back) {
		return report, errors.New("encrypted target failed full entry verification")
	}
	after, e = CaptureSourceGeneration(source)
	if e != nil || !sameGeneration(before, after) {
		return report, errors.New("source changed before final verification; discard validation snapshot")
	}
	report.Migrated = len(plain)
	report.Verified = len(back)
	return report, nil
}

// Link publishes exclusively without overwriting any concurrent target. Both
// names are siblings: only a completed fsync'd encrypted file is published.
func writeNewAtomic(path string, b []byte) error {
	dir := filepath.Dir(path)
	f, e := os.CreateTemp(dir, ".secrets.enc.import-*")
	if e != nil {
		return errors.New("encrypted staging creation failed")
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(b)
	}
	if e == nil {
		e = f.Sync()
	}
	if e == nil {
		e = f.Close()
	}
	if e != nil {
		return errors.New("encrypted staging durable write failed")
	}
	if e = os.Link(f.Name(), path); e != nil {
		return errors.New("encrypted destination exists or cannot be published")
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}

func pathContains(parent, child string) bool {
	rel, e := filepath.Rel(parent, child)
	return e == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
