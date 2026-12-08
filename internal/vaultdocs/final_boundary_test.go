package vaultdocs

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecoveryAmbiguousLegacyPrefixIsPreserved(t *testing.T) {
	for _, state := range []string{"running", "error"} {
		t.Run(state, func(t *testing.T) { testRecoveryAmbiguousLegacyPrefix(t, state) })
	}
}
func testRecoveryAmbiguousLegacyPrefix(t *testing.T, secondState string) {
	s, _ := runReadFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	vid, err := s.vault.Store().CreateVault(ctx, "ws1", "owned", root, false)
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"01KAAAAA000000000000000001", "01KAAAAA000000000000000002"} {
		run := recoveryRun()
		run.ID = id
		run.VaultID = vid
		if i == 1 {
			run.State = secondState
		}
		if err := s.repo.Upsert(ctx, RunToRow(run)); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(root, "_drafts/docs-run-01KAAAAA/owned.md")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("ambiguous legacy data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.repo.RecoverInterrupted(ctx, s.vault); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "ambiguous legacy data" {
		t.Fatal("ambiguous legacy drafts were moved", err)
	}
}

func TestHTTPSourceDeepIgnoredFieldsMaterializeBeforeGoJSON(t *testing.T) {
	body := `{"prompt":"owned","agents":[{"provider":"fixture","ignored":` + strings.Repeat("[", 10020) + `0` + strings.Repeat("]", 10020) + `}]}`
	r := httptest.NewRequest("POST", "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	raw, ok := docsHTTPFields(w, r, runRequestSchema)
	if !ok {
		t.Fatalf("source-ignored deep field must not hit Go's independent scanner: %d %s", w.Code, w.Body.String())
	}
	got, err := DecodeRunRequest(raw)
	if err != nil || len(got.Agents) != 1 || got.Agents[0].Provider != "fixture" {
		t.Fatal(got, err)
	}
}

func TestCapturedSourceHomeIsIndependentOfSelectedProviderAuthority(t *testing.T) {
	f := newLiveRuntimeFixture(t)
	for _, raw := range []string{"", t.TempDir()} {
		want := raw
		o := f.options
		o.SourceHome = &raw
		s, err := New(context.Background(), o)
		if err != nil {
			t.Fatal("raw source HOME is data for skill fallback, not provider authority", err)
		}
		if s.sourceHome == nil || *s.sourceHome != raw {
			t.Fatal("source presence lost", s.sourceHome)
		}
		raw += "changed"
		if *s.sourceHome != want {
			t.Fatal("captured root not cloned")
		}
		s.Close()
	}
	o := f.options
	o.Home = t.TempDir()
	if s, err := New(context.Background(), o); err == nil || s != nil {
		t.Fatal("foreign manager/trust authority accepted")
	}
	if f.options.Manager.LiveCount() != 0 {
		t.Fatal("constructor launched a provider")
	}
}

func TestCapturedEmptyStandardTempRootRetainsRelativeSourceSpelling(t *testing.T) {
	f := newLiveRuntimeFixture(t)
	o := f.options
	o.TempDir = ""
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal("explicit empty std::env::temp_dir root rejected", err)
	}
	defer s.Close()
	path := s.newDonePath()
	if filepath.IsAbs(path) || !strings.HasPrefix(path, "otto-vaultdocs-done-") || !strings.HasSuffix(path, ".json") {
		t.Fatal("raw temporary root changed", path)
	}
	if f.options.Manager.LiveCount() != 0 {
		t.Fatal("constructor launched provider")
	}
}

func TestRecoveryFullRunIdentityDoesNotTrashConcurrentOrLegacyDrafts(t *testing.T) {
	root := t.TempDir()
	a, b := "01KAAAAA000000000000000001", "01KAAAAA000000000000000002"
	for _, id := range []string{a, b, a[:8]} {
		dir := filepath.Join(root, "_drafts", "docs-run-"+id)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "owned.md"), []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !TrashOrphanDrafts(root, a) {
		t.Fatal("full run draft was not recovered")
	}
	if _, err := os.Stat(filepath.Join(root, "_drafts", "docs-run-"+a)); !os.IsNotExist(err) {
		t.Fatal("owned full run remained", err)
	}
	for _, id := range []string{b, a[:8]} {
		data, err := os.ReadFile(filepath.Join(root, "_drafts", "docs-run-"+id, "owned.md"))
		if err != nil || string(data) != id {
			t.Fatal("another run's drafts were changed", id, err)
		}
	}
	if !TrashOrphanDrafts(root, b) {
		t.Fatal("second full run draft was not independently recovered")
	}
	if data, err := os.ReadFile(filepath.Join(root, "_drafts", "docs-run-"+a[:8], "owned.md")); err != nil || string(data) != a[:8] {
		t.Fatal("legacy draft changed", err)
	}
}
