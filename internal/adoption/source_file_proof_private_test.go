package adoption

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/secrets"
	"path/filepath"
	"strings"
	"testing"
)

func sourceFilePreparedFixture(t *testing.T) preparedFixture {
	t.Helper()
	f := fixture(t)
	plain := filepath.Join(f.input.SourceProfile, secrets.PlaintextFile)
	mustWrite(t, plain, []byte(`{"fixture-opaque-reference":"synthetic-sensitive-value"}`))
	proof := map[string]any{"format_version": 1, "generation": f.input.Generation, "database_sha256": fileSHA(t, filepath.Join(f.input.SourceProfile, "otto.db")), "encrypted_sha256": "", "plaintext_sha256": fileSHA(t, plain), "normal_credential_mode": "plaintext", "normal_default_constructor": true, "referenced_secrets": 1, "resolved_secrets": 1, "existing_accounts": 1, "runtime_started": false, "outward_effects": false, "source_selected_mode": "file", "source_selectors": map[string]string{"OTTO_SECRETS": "file", "OTTO_SECRETS_ALLOW_PLAINTEXT": "1"}, "source_selector_sha256": strings.Repeat("c", 64), "source_generation_sha256": strings.Repeat("d", 64), "source_generation_verified": true}
	f.input.Credentials = writeArtifact(t, f.input.Credentials.Path, proof)
	for path := range f.sourceTrees {
		f.sourceTrees[path] = treeSHA(t, path)
	}
	return f
}
func TestPrepareSourceFileProofAcceptsPinnedSourcePreferenceWithoutEncryptedUpgrade(t *testing.T) {
	for _, keepEncrypted := range []bool{false, true} {
		t.Run(map[bool]string{false: "file-only", true: "preserved-encrypted-artifact"}[keepEncrypted], func(t *testing.T) {
			f := sourceFilePreparedFixture(t)
			if !keepEncrypted {
				if e := os.Remove(filepath.Join(f.input.SourceProfile, secrets.EncryptedFile)); e != nil {
					t.Fatal(e)
				}
				f.sourceTrees[f.input.SourceProfile] = treeSHA(t, f.input.SourceProfile)
			}
			p, e := Prepare(context.Background(), f.input)
			if e != nil {
				t.Fatal("source-selected qualified file preference was rejected")
			}
			if p == nil {
				t.Fatal("no private prepared selection")
			}
			if string(mustRead(t, filepath.Join(p.ProfileDirectory(), secrets.PlaintextFile))) != `{"fixture-opaque-reference":"synthetic-sensitive-value"}` {
				t.Fatal("source file credential content changed")
			}
			assertSources(t, f)
		})
	}
}
func TestPrepareSourceFileProofStillRequiresExactPositiveGenerationAndSelectorEvidence(t *testing.T) {
	for _, kind := range []string{"missing-selector", "wrong-selector", "generation-false", "generation-missing", "plaintext-sha", "selector-pin"} {
		t.Run(kind, func(t *testing.T) {
			f := sourceFilePreparedFixture(t)
			var v map[string]any
			if json.Unmarshal(mustRead(t, f.input.Credentials.Path), &v) != nil {
				t.Fatal("fixture decode")
			}
			switch kind {
			case "missing-selector":
				delete(v, "source_selectors")
			case "wrong-selector":
				v["source_selectors"] = map[string]string{"OTTO_SECRETS": "encrypted", "OTTO_SECRETS_ALLOW_PLAINTEXT": "1"}
			case "generation-false":
				v["source_generation_verified"] = false
			case "generation-missing":
				delete(v, "source_generation_verified")
			case "plaintext-sha":
				v["plaintext_sha256"] = strings.Repeat("0", 64)
			case "selector-pin":
				v["source_selector_sha256"] = ""
			}
			f.input.Credentials = writeArtifact(t, f.input.Credentials.Path, v)
			for path := range f.sourceTrees {
				f.sourceTrees[path] = treeSHA(t, path)
			}
			if _, e := Prepare(context.Background(), f.input); e == nil {
				t.Fatal("invalid file source provenance admitted")
			}
			assertSources(t, f)
		})
	}
}
