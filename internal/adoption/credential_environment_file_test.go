package adoption

import (
	"context"
	"os"
	"otto/internal/secrets"
	"path/filepath"
	"reflect"
	"testing"
)

func TestAdmittedCredentialEnvironmentPreservesPinnedFileAndLegitimateTargetEdits(t *testing.T) {
	f := sourceFilePreparedFixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	finish(t, p, f.input)
	a, err := p.CommittedStartupAdmission(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Legitimate target credential edits do not invalidate immutable provenance.
	if err := os.WriteFile(filepath.Join(p.ProfileDirectory(), secrets.PlaintextFile), []byte(`{"new-reference":"synthetic-new-value"}`), 0600); err != nil {
		t.Fatal(err)
	}
	base := []string{"PATH=/synthetic/bin", "OTTO_SECRETS=keychain", "OTTO_SECRETS_ALLOW_PLAINTEXT=0", "OTTO_SECRETS=encrypted"}
	before := append([]string{}, base...)
	got, err := a.CredentialEnvironment(context.Background(), p.ProfileDirectory(), base)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"PATH=/synthetic/bin", "OTTO_SECRETS=file", "OTTO_SECRETS_ALLOW_PLAINTEXT=1"}
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(base, before) {
		t.Fatal("source policy lost or caller environment changed")
	}
	if _, err := a.CredentialEnvironment(context.Background(), f.input.SourceProfile, base); err == nil {
		t.Fatal("source profile acquired target mode authority")
	}
}
