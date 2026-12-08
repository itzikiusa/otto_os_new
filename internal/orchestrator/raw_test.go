package orchestrator

import (
	"otto/internal/serdejson"
	"strings"
	"testing"
)

func TestRawParsersKeepEarlySourceTypeError(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		parse     func([]byte) *serdejson.Error
	}{
		{"action", `{"action":false,"late":[}`, func(b []byte) *serdejson.Error { _, e := ParseAction(b); return e }},
		{"plan", `[{"action":false,"late":[}]`, func(b []byte) *serdejson.Error { _, e := ParseActionPlan(b); return e }},
		{"execute", `{"plan":[{"action":false,"late":[}]}`, func(b []byte) *serdejson.Error { _, e := ParseExecutePlanRequest(b); return e }},
		{"request", `{"text":4,"late":[}`, func(b []byte) *serdejson.Error { _, e := ParseOrchestrateRequest(b); return e }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := tc.parse([]byte(tc.raw))
			if e == nil || e.Category != serdejson.Data || !strings.Contains(e.Message, "invalid type:") {
				t.Fatalf("late malformed JSON shadowed source early type error: %v", e)
			}
		})
	}
}
func TestRawParsersKeepLeadingWhitespaceAndRejectTrailing(t *testing.T) {
	_, e := ParseAction([]byte(" \n {\"action\":false}"))
	if e == nil || e.Line != 2 || e.Column <= 1 {
		t.Fatal(e)
	}
	for _, parse := range []func([]byte) *serdejson.Error{
		func(b []byte) *serdejson.Error { _, e := ParseAction(b); return e },
	} {
		if e := parse([]byte(`{"action":"broadcast","text":"x"} true`)); e == nil || e.Category != serdejson.Syntax || e.Message != "trailing characters" {
			t.Fatal(e)
		}
	}
}
