package scripts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestFrozenSourceOutcomesDecodeWithoutSemanticReinterpretation(t *testing.T) {
	raw, err := os.ReadFile("testdata/source-outcomes.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		SourceReportSHA    string `json:"source_report_sha256"`
		BuildProvenanceSHA string `json:"build_provenance_sha256"`
		Cases              []struct {
			ID      string          `json:"id"`
			Outcome json.RawMessage `json:"outcome"`
		} `json:"cases"`
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.SourceReportSHA != "e7274e3eb56a4964cc4b6e5d3a5d65b4a798170eaf4c22ea7d65ce6dfb8e285f" || fixture.BuildProvenanceSHA != "e337d4efdbab3a3a113bbf145ac714232aaae58533218a9bf36e8458b08532ec" || len(fixture.Cases) != 53 {
		t.Fatal("frozen-source outcome identity changed")
	}
	digest := sha256.Sum256(raw)
	if hex.EncodeToString(digest[:]) != "7ab8c0c15feaa47e398ca443532651ecaf738e85cf3d2287e370c26130953551" {
		t.Fatal("source outcome fixture bytes changed")
	}
	for _, row := range fixture.Cases {
		t.Run(row.ID, func(t *testing.T) {
			outcome, err := DecodeOutcome(row.Outcome)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(outcome)
			if err != nil {
				t.Fatal(err)
			}
			var actual, expected any
			if err = json.Unmarshal(encoded, &actual); err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(row.Outcome, &expected); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(actual, expected) {
				t.Fatalf("source outcome fields/types/defaults changed: actual=%s source=%s", encoded, row.Outcome)
			}
		})
	}
}
