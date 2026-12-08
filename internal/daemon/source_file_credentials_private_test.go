package daemon

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/adoption"
	"otto/internal/adoptionqualify"
	"otto/internal/secrets"
	"path/filepath"
	"strings"
	"testing"
)

func fileModeFixture(t *testing.T) (credentialAssessmentFixtureState, *adoptionqualify.Snapshot, adoption.PinnedFile, adoption.PinnedFile, map[string]string) {
	t.Helper()
	f, s, _, values := assessmentEncryptedSnapshot(t, false)
	dir := s.ProfileDirectory()
	if e := os.Remove(filepath.Join(dir, secrets.EncryptedFile)); e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(values)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, secrets.PlaintextFile), raw, 0600); e != nil {
		t.Fatal(e)
	}
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	selectors := credentialAssessmentPut(t, filepath.Join(root, "selectors.json"), map[string]any{"scope": "synthetic selector metadata", "selectors": map[string]string{"OTTO_SECRETS": "file", "OTTO_SECRETS_ALLOW_PLAINTEXT": "1"}})
	capture := credentialAssessmentPut(t, filepath.Join(root, "capture.json"), map[string]any{"format_version": 1, "generation": s.Generation(), "database_sha256": s.DatabaseSHA256(), "plaintext_sha256": credentialAssessmentHash(raw), "source_selector_sha256": selectors.SHA256, "source_generation_sha256": strings.Repeat("c", 64), "source_generation_verified": true, "source_selected_mode": "file"})
	f.tree = credentialAssessmentTree(t, dir)
	return f, s, selectors, capture, values
}
func TestFileSelectedAssessmentPreservesNormalConstructorZeroNativeAndPrivateValues(t *testing.T) {
	f, s, selectors, capture, values := fileModeFixture(t)
	t.Setenv("OTTO_SECRETS", "keychain")
	t.Setenv("OTTO_SECRETS_ALLOW_PLAINTEXT", "0")
	report, e := AssessInactiveFileCredentials(context.Background(), s, selectors, capture)
	if e != nil {
		t.Fatal("source-selected file assessment failed")
	}
	if report.Mode != "plaintext" || report.SourceSelectedMode != "file" || !report.NormalDefaultConstructor || report.NativeCalls != 0 || report.References != 4 || report.Resolved != 4 || report.PlaintextEntries != 4 || report.Accounts != 3 || !report.SourceGenerationVerified {
		t.Fatal("file source semantics/counts lost")
	}
	if report.Runtime || report.Outward || report.FinalFreshness || report.ActualPasswordLoginVerified {
		t.Fatal("assessment promoted runtime/login/freshness")
	}
	raw, _ := json.Marshal(report)
	for ref, value := range values {
		if strings.Contains(string(raw), ref) || strings.Contains(string(raw), value) {
			t.Fatal("file credential assessment exposed material")
		}
	}
	credentialAssessmentAssertTree(t, f)
}
func TestFileSelectedAssessmentRejectsPinsWrongSelectorAndChangedStoreWithoutFallback(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"selector-pin", "capture-pin", "wrong-selector", "changed-store", "wiping-residue", "missing-reference"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f, s, selectors, capture, _ := fileModeFixture(t)
			switch kind {
			case "selector-pin":
				selectors.SHA256 = strings.Repeat("0", 64)
			case "capture-pin":
				capture.SHA256 = strings.Repeat("0", 64)
			case "wrong-selector":
				selectors = credentialAssessmentPut(t, selectors.Path, map[string]any{"selectors": map[string]string{"OTTO_SECRETS": "encrypted", "OTTO_SECRETS_ALLOW_PLAINTEXT": "1"}})
			case "changed-store":
				if e := os.WriteFile(filepath.Join(s.ProfileDirectory(), secrets.PlaintextFile), []byte(`{"synthetic":"changed"}`), 0600); e != nil {
					t.Fatal(e)
				}
			case "wiping-residue":
				if e := os.WriteFile(filepath.Join(s.ProfileDirectory(), secrets.WipingFile), []byte("synthetic"), 0600); e != nil {
					t.Fatal(e)
				}
			case "missing-reference":
				raw := []byte(`{"unreferenced-generation-entry":"synthetic"}`)
				if e := os.WriteFile(filepath.Join(s.ProfileDirectory(), secrets.PlaintextFile), raw, 0600); e != nil {
					t.Fatal(e)
				}
				capture = credentialAssessmentPut(t, capture.Path, map[string]any{"format_version": 1, "generation": s.Generation(), "database_sha256": s.DatabaseSHA256(), "plaintext_sha256": credentialAssessmentHash(raw), "source_selector_sha256": selectors.SHA256, "source_generation_sha256": strings.Repeat("c", 64), "source_generation_verified": true, "source_selected_mode": "file"})
			}
			f.tree = credentialAssessmentTree(t, s.ProfileDirectory())
			report, e := AssessInactiveFileCredentials(context.Background(), s, selectors, capture)
			if e == nil || report.FormatVersion != 0 {
				t.Fatal("bad source file qualification became success")
			}
			if strings.Contains(e.Error(), "synthetic") {
				t.Fatal("raw material/error exposed")
			}
			credentialAssessmentAssertTree(t, f)
		})
	}
}
func TestFileSelectedAssessmentAllowsEncryptedArtifactBesideExplicitExistingPlaintext(t *testing.T) {
	t.Parallel()
	f, s, selectors, capture, _ := fileModeFixture(t)
	if e := os.WriteFile(filepath.Join(s.ProfileDirectory(), secrets.EncryptedFile), []byte("preserved-old-encrypted-artifact"), 0600); e != nil {
		t.Fatal(e)
	}
	f.tree = credentialAssessmentTree(t, s.ProfileDirectory())
	report, e := AssessInactiveFileCredentials(context.Background(), s, selectors, capture)
	if e != nil || report.Mode != "plaintext" || report.NativeCalls != 0 {
		t.Fatal("explicit file source forced encrypted artifact")
	}
	credentialAssessmentAssertTree(t, f)
}
