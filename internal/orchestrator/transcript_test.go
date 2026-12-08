package orchestrator

import "testing"

func TestSourceCompletedTurnHelpers(t *testing.T) {
	for _, tc := range []struct {
		body  string
		reply *string
		count uint64
	}{
		{"", nil, 0},
		{`{"message":{"role":"assistant","content":[{"type":"text","text":"a"},{"type":"tool_use","text":"ignore"},{"type":"text","text":"b"}],"stop_reason":"end_turn"}}`, strptr("a\nb"), 1},
		{`{"message":{"role":"assistant","content":[{"type":"text","text":"mid"}],"stop_reason":"tool_use"}}`, nil, 0},
		{`{"message":{"role":"assistant","content":[{"type":"text","text":" "}],"stop_reason":"end_turn"}}`, nil, 0},
		{finalOne + "\n" + finalTwo + "\n" + `{"message":`, strptr("final λ"), 2},
		{finalOne + "\n" + `{"isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"child"}],"stop_reason":"end_turn"}}`, strptr("first"), 1},
	} {
		optional(t, CompletedTurnText(tc.body), tc.reply)
		if n := CompletedTurnCount(tc.body); n != tc.count {
			t.Fatalf("%d != %d", n, tc.count)
		}
	}
	optional(t, TranscriptAPIError(apiErr+"\n"+apiErr), strptr("model not found"))
	optional(t, TranscriptAPIError(finalOne), nil)
}
func strptr(s string) *string { return &s }
func TestSourceLastUserText(t *testing.T) {
	base := `{"message":{"role":"user","content":"do the thing"}}`
	for _, suffix := range []string{
		`{"message":{"role":"assistant","content":"ignore"}}`,
		`{"message":{"role":"user","content":[{"type":"tool_result","content":"tool output"}]}}`,
		`{"isMeta":true,"message":{"role":"user","content":"meta prompt"}}`,
		`{"isCompactSummary":true,"message":{"role":"user","content":"summary"}}`,
	} {
		optional(t, LastUserText(base+"\n"+suffix), strptr("do the thing"))
	}
	optional(t, LastUserText(`{"message":{"role":"user","content":[{"type":"text","text":"hello"},{"type":"text","text":"world"}]}}`), strptr("hello\nworld"))
	optional(t, LastUserText(""), nil)
}
