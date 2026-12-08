package review

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSourcePersistedDTODefaultsAndStrictness(t *testing.T) {
	var a AgentConfig
	if e := json.Unmarshal([]byte(`{"name":"a","provider":"codex","model":"","prompt":"p"}`), &a); e != nil || a.Providers == nil || a.Skill != "" {
		t.Fatal(a, e)
	}
	for _, raw := range []string{`{"name":"a","provider":"x","model":""}`, `{"name":"a","provider":"x","model":"","prompt":"p","providers":null}`, `{"name":"a","provider":"x","model":"","prompt":"p","name":"b"}`, `{"name":"a","provider":"x","model":"","prompt":null}`} {
		if json.Unmarshal([]byte(raw), &a) == nil {
			t.Fatal("accepted", raw)
		}
	}
	var c Config
	raw := `{"agents":[],"summarizer":{"name":"s","provider":"claude","model":"","prompt":""},"timeout_secs":18446744073709551615}`
	if e := json.Unmarshal([]byte(raw), &c); e != nil || c.CustomPresets == nil || c.TimeoutSeconds == nil || *c.TimeoutSeconds != ^uint64(0) {
		t.Fatal(c, e)
	}
	if json.Unmarshal([]byte(strings.Replace(raw, `"timeout_secs":18446744073709551615`, `"mode":" fan_out "`, 1)), &c) == nil {
		t.Fatal("serde enum must not trim")
	}
	var s AgentState
	if e := json.Unmarshal([]byte(`{"name":"a","provider":"x","model":"","status":"done","note":"","comment_count":0}`), &s); e != nil || s.Findings == nil || s.LensSlugs == nil || s.Fallback {
		t.Fatal(s, e)
	}
	if json.Unmarshal([]byte(`{"name":"a","provider":"x","model":"","status":"done","note":"","comment_count":0,"fallback":null}`), &s) == nil {
		t.Fatal("null nonoptional bool")
	}
}
func TestSourceLinesPreservesLoneTerminalCR(t *testing.T) {
	got := sourceLines("a\r\nb\r")
	if len(got) != 2 || got[0] != "a" || got[1] != "b\r" {
		t.Fatal(got)
	}
}
