package daemon

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"otto/internal/adoptionqualify"
	"otto/internal/secrets"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type assessmentMasterOnlyBackend struct {
	mu      sync.Mutex
	key     secrets.MasterKey
	missing bool
	gets    int
}

func (b *assessmentMasterOnlyBackend) Get(service, account string) (string, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gets++
	if service != secrets.ServiceName || account != secrets.MasterKeyAccount {
		panic("assessment crossed master-only native boundary")
	}
	if b.missing {
		return "", false, nil
	}
	return hex.EncodeToString(b.key[:]), true, nil
}
func (*assessmentMasterOnlyBackend) Add(string, string, string) (bool, error) {
	panic("assessment forwarded native Add")
}
func (*assessmentMasterOnlyBackend) Set(string, string, string) error {
	panic("assessment forwarded native Set")
}
func (*assessmentMasterOnlyBackend) Delete(string, string) error {
	panic("assessment forwarded native Delete")
}
func assessmentEncryptedSnapshot(t *testing.T, missingRef bool) (credentialAssessmentFixtureState, *adoptionqualify.Snapshot, *assessmentMasterOnlyBackend, map[string]string) {
	t.Helper()
	f := credentialAssessmentFixture(t)
	backend := &assessmentMasterOnlyBackend{}
	for i := range backend.key {
		backend.key[i] = byte(i + 1)
	}
	values := map[string]string{"opaque-fixture-ref": "private-synthetic-connection-value", "otto.api.request.req1": `{"token":"private-synthetic-api-token"}`, "otto.api.env.env1": `{"TOKEN":"private-synthetic-environment-value"}`, "unreferenced-generation-entry": "private-synthetic-orphan-value"}
	if missingRef {
		delete(values, "opaque-fixture-ref")
	}
	raw, err := secrets.Seal(backend.key, values)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte("OTTOSEC1")) {
		t.Fatal("fixture is not actual normal ciphertext format")
	}
	if err = os.WriteFile(filepath.Join(filepath.Dir(f.input.Database), secrets.EncryptedFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := adoptionqualify.VerifyMetadata(context.Background(), f.input)
	if err != nil {
		t.Fatal("actual copied metadata prerequisite", err)
	}
	f.tree = credentialAssessmentTree(t, filepath.Dir(f.input.Database))
	return f, snapshot, backend, values
}
func TestInactiveCredentialAssessmentUsesActualNormalFactoryAndReadOnlyCopy(t *testing.T) {
	t.Setenv("OTTO_SECRETS", "file")
	t.Setenv("OTTO_SECRETS_ALLOW_PLAINTEXT", "1") // Captured normal emptyenv must win.
	f, snapshot, backend, values := assessmentEncryptedSnapshot(t, false)
	report, err := AssessInactiveCredentials(context.Background(), snapshot, backend)
	if err != nil {
		t.Fatal(err)
	}
	if report.FormatVersion != 1 || report.Generation != f.input.Generation || report.DatabaseSHA256 != snapshot.DatabaseSHA256() || report.EncryptedSHA256 != credentialAssessmentHash(credentialAssessmentRead(t, filepath.Join(snapshot.ProfileDirectory(), secrets.EncryptedFile))) {
		t.Fatal("assessment lost actual pinned copy generation")
	}
	if report.Mode != "encrypted" || !report.NormalDefaultConstructor || report.References != 4 || report.Resolved != 4 || report.EncryptedEntries != 4 || report.Accounts != 3 || report.DirectOccurrences != 1 || report.EmbeddedOccurrences != 2 {
		t.Fatalf("actual credential constructor/SQL/native-reference scope changed: %+v", report)
	}
	if report.ReferenceScope == "" || len(report.ReferenceSetSHA256) != 64 || report.Runtime || report.Outward || report.FinalFreshness || report.ActualPasswordLoginVerified {
		t.Fatal("read-only assessment promoted unrelated runtime/login/final acceptance")
	}
	backend.mu.Lock()
	gets := backend.gets
	backend.mu.Unlock()
	if gets != 1 {
		t.Fatalf("normal encrypted accessor native master reads=%d, want1", gets)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for ref, value := range values {
		if bytes.Contains(raw, []byte(value)) || bytes.Contains(raw, []byte(ref)) {
			t.Fatal("qualification report exposed credential material or opaque reference")
		}
	}
	for _, poison := range []string{"never-output-plaintext", "synthetic-adapter-only-password", "$argon2"} {
		if bytes.Contains(raw, []byte(poison)) {
			t.Fatal("qualification exposed copied account/content")
		}
	}
	credentialAssessmentAssertTree(t, f)
}
func TestInactiveCredentialAssessmentMissingReferenceNeverUsesLegacyKeychainFallback(t *testing.T) {
	t.Parallel()
	f, snapshot, backend, _ := assessmentEncryptedSnapshot(t, true)
	report, err := AssessInactiveCredentials(context.Background(), snapshot, backend)
	if err == nil {
		t.Fatalf("missing SQL credential became qualified report: %+v", report)
	}
	backend.mu.Lock()
	gets := backend.gets
	backend.mu.Unlock()
	if gets != 1 {
		t.Fatal("normal encrypted constructor/accessor was not actually exercised", gets)
	}
	if strings.Contains(err.Error(), "opaque-fixture-ref") || strings.Contains(err.Error(), "private-synthetic") {
		t.Fatal("qualification error exposed reference/value")
	}
	credentialAssessmentAssertTree(t, f)
}
func TestInactiveCredentialAssessmentMissingMasterNeverCreatesOrReplacesKey(t *testing.T) {
	t.Parallel()
	f, snapshot, backend, _ := assessmentEncryptedSnapshot(t, false)
	backend.missing = true
	if _, err := AssessInactiveCredentials(context.Background(), snapshot, backend); err == nil {
		t.Fatal("missing native master accepted")
	}
	backend.mu.Lock()
	gets := backend.gets
	backend.mu.Unlock()
	if gets != 1 {
		t.Fatal("actual read-only master lookup did not run exactlyonce", gets)
	}
	credentialAssessmentAssertTree(t, f)
}
func TestInactiveCredentialAssessmentRefusesSweepCandidatesWithoutCleanupWrites(t *testing.T) {
	t.Parallel()
	for _, name := range []string{secrets.PlaintextFile, secrets.WipingFile} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, snapshot, backend, _ := assessmentEncryptedSnapshot(t, false)
			path := filepath.Join(snapshot.ProfileDirectory(), name)
			// All-zero plaintext and .wiping are exactly what the normal constructor's
			// source cleanup would mutate. Assessment must refuse before calling it.
			if err := os.WriteFile(path, make([]byte, 32), 0600); err != nil {
				t.Fatal(err)
			}
			f.tree = credentialAssessmentTree(t, snapshot.ProfileDirectory())
			if _, err := AssessInactiveCredentials(context.Background(), snapshot, backend); err == nil {
				t.Fatal("cleanup-bearing copy admitted")
			}
			backend.mu.Lock()
			gets := backend.gets
			backend.mu.Unlock()
			if gets != 0 {
				t.Fatal("residue refusal crossed native access boundary", gets)
			}
			credentialAssessmentAssertTree(t, f)
		})
	}
}
func TestInactiveCredentialAssessmentRejectsChangedCopiedDBBeforeNativeRead(t *testing.T) {
	t.Parallel()
	f, snapshot, backend, _ := assessmentEncryptedSnapshot(t, false)
	if err := os.WriteFile(f.input.Database, []byte("private changed inactive copy"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := AssessInactiveCredentials(context.Background(), snapshot, backend); err == nil {
		t.Fatal("changed metadata copy qualified credentials")
	}
	backend.mu.Lock()
	gets := backend.gets
	backend.mu.Unlock()
	if gets != 0 {
		t.Fatal("stale copied DB reached native reader")
	}
}
