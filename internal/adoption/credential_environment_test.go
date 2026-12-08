package adoption

import (
	"context"
	"reflect"
	"testing"
)

func TestAdmittedCredentialEnvironmentPinsLegacyEncryptedWithoutAmbientMerge(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	finish(t, p, f.input)
	a, err := p.CommittedStartupAdmission(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	base := []string{"PATH=/synthetic/bin", "OTTO_SECRETS=file", "OTTO_SECRETS_ALLOW_PLAINTEXT=1", "OTTO_SECRETS=keychain", "HOME=/synthetic/home"}
	before := append([]string{}, base...)
	got, err := a.CredentialEnvironment(context.Background(), p.ProfileDirectory(), base)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"PATH=/synthetic/bin", "HOME=/synthetic/home", "OTTO_SECRETS=encrypted", "OTTO_SECRETS_ALLOW_PLAINTEXT=0"}
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(base, before) {
		t.Fatal("pinned mode or caller environment fidelity failed")
	}
	got[0] = "changed"
	if base[0] != before[0] {
		t.Fatal("caller slice aliased")
	}
}
func TestAdmittedCredentialEnvironmentRejectsUnqualifiedAdmission(t *testing.T) {
	for _, a := range []*StartupAdmission{nil, {}} {
		if _, err := a.CredentialEnvironment(context.Background(), "/synthetic/profile", []string{"OTTO_SECRETS=file"}); err == nil {
			t.Fatal("unqualified mode override accepted")
		}
	}
}
