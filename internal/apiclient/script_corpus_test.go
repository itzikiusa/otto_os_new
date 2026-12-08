package apiclient

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// This checks fixture integrity only. It never counts an unexecuted JavaScript
// case as passing semantic compatibility; every exact outcome still needs Boa.
func TestScriptAcceptanceCorpusIntegrity(t *testing.T) {
	var corpus struct {
		Source struct {
			BoaEngine string `json:"boa_engine"`
			Wrappers  map[string]struct{ Path, SHA256 string }
		}
		Cases []struct {
			ID, Kind, Code, ExpectedBasis string
			Ctx                           map[string]json.RawMessage
			ExpectedSubset                map[string]json.RawMessage `json:"expected_subset"`
			OraclePending                 bool                       `json:"source_oracle_pending"`
			ExactRequired                 bool                       `json:"exact_source_outcome_required"`
		}
	}
	raw, e := os.ReadFile("testdata/scripts/corpus.json")
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &corpus); e != nil {
		t.Fatal(e)
	}
	if corpus.Source.BoaEngine != "0.22.0" || len(corpus.Cases) != 53 || len(corpus.Source.Wrappers) != 3 {
		t.Fatal("corpus source/count mismatch")
	}
	for _, wrapper := range corpus.Source.Wrappers {
		raw, e := os.ReadFile(filepath.Join("testdata/scripts", filepath.Base(wrapper.Path)))
		if e != nil {
			t.Fatal(e)
		}
		hash := sha256.Sum256(raw)
		if hex.EncodeToString(hash[:]) != wrapper.SHA256 {
			t.Fatal("wrapper differs from pinned source snapshot", wrapper.Path)
		}
	}
	seen := map[string]bool{}
	for _, c := range corpus.Cases {
		if c.ID == "" || seen[c.ID] || !c.ExactRequired || !c.OraclePending {
			t.Fatal("invalid/unobserved fixture status", c.ID)
		}
		seen[c.ID] = true
		if c.Kind != "pre" && c.Kind != "post" {
			t.Fatal(c.ID, c.Kind)
		}
		key := "req"
		if c.Kind == "post" {
			key = "resp"
		}
		if c.Ctx["vars"] == nil || c.Ctx[key] == nil {
			t.Fatal(c.ID, "missing script context")
		}
	}
	for _, id := range []string{"source-pre-mutation", "source-post-tests", "source-syntax-error", "source-runaway-loop", "source-empty", "json-lone-surrogate", "bigint-json-error", "nan-infinity", "promise-job-behavior", "request-type-corruption"} {
		if !seen[id] {
			t.Fatal("required source/compatibility obligation missing", id)
		}
	}
}
