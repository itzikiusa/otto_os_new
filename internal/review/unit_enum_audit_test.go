package review

import (
	"encoding/json"
	"testing"
)

func TestAuditSourceUnitEnumMapReviewMode(t *testing.T) {
	raw := []byte(`{"agents":[],"summarizer":{"name":"s","provider":"p","model":"m","prompt":"x"},"mode":{"orchestrator":null}}`)
	var got Config
	if e := json.Unmarshal(raw, &got); e != nil {
		t.Fatalf("source-valid ReviewConfig mode rejected: %v", e)
	}
	if got.Mode == nil || *got.Mode != Orchestrator {
		t.Fatal("source enum map lost", got.Mode)
	}
}

func TestAuditSourceUnitEnumMapReviewModeShapesAndControls(t *testing.T) {
	for _, raw := range []string{
		`{"agents":[],"summarizer":{"name":"s","provider":"p","model":"m","prompt":"x"},"mode":"orchestrator"}`,
		`[[],["s","p",[],"m","x",""],[],null,null,{"orchestrator":null}]`,
	} {
		var got Config
		if e := json.Unmarshal([]byte(raw), &got); e != nil || got.Mode == nil || *got.Mode != Orchestrator {
			t.Fatalf("source valid shape: %v mode%v", e, got.Mode)
		}
	}
	prefix := `{"agents":[],"summarizer":{"name":"s","provider":"p","model":"m","prompt":"x"},"mode":`
	for _, mode := range []string{`{"orchestrator":true}`, `{"unknown":null}`, `{"orchestrator":null,"orchestrator":null}`, `true`, `1`} {
		var got Config
		if json.Unmarshal([]byte(prefix+mode+`}`), &got) == nil {
			t.Fatal("invalid mode accepted", mode)
		}
	}
	var optional Config
	if e := json.Unmarshal([]byte(prefix+`null}`), &optional); e != nil || optional.Mode != nil {
		t.Fatal("optional null changed", e)
	}
}
