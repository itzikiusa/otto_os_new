package improve

import (
	"encoding/json"
	"otto/internal/transcript"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

const sourceDigestJSONL = `{"message":{"role":"user","content":[{"type":"text","text":"refund please"}]}}
{"message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","name":"Skill","input":{"skill":"support-triage-router"}}]}}
{"message":{"role":"user","content":[{"type":"tool_result","is_error":true,"content":"boom"}]}}
{"message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"routed to billing"}]}}
`

func digestRecord(v any) string {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	return string(b)
}
func TestSourceDigestExtractsSkillsTurnsErrorsText(t *testing.T) {
	t.Parallel()
	d := DigestFromJSONL("sess_1", "Slack chat", sourceDigestJSONL)
	if d.SessionID != "sess_1" || d.Title != "Slack chat" || !reflect.DeepEqual(d.SkillsUsed, []string{"support-triage-router"}) || d.ToolErrors != 1 || d.Turns < 2 || !strings.Contains(d.Text, "refund please") || !strings.Contains(d.Text, "routed to billing") {
		t.Fatalf("%+v", d)
	}
}
func TestSourceDigestLatestCorrectionSurvivesLongHistory(t *testing.T) {
	t.Parallel()
	body := digestRecord(map[string]any{"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": strings.Repeat("old ", 3000)}}}}) + "\n" + digestRecord(map[string]any{"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "Correction: never drop review comments for brevity"}}}})
	d := DigestFromJSONL("s", "title", body)
	if !strings.Contains(d.Text, "Correction: never drop review comments") || utf8.RuneCountInString(d.Text) > PerSessionTextCap {
		t.Fatalf("%+v", d)
	}
}
func TestSourceDigestCodexDeduplicatesEventAndResponseMessages(t *testing.T) {
	t.Parallel()
	body := `{"type":"event_msg","payload":{"type":"user_message","message":"Please use $correctness-review for this fix"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Please use $correctness-review for this fix"}]}}
{"type":"event_msg","payload":{"type":"agent_message","message":"I will verify the failure"}}
`
	d := DigestForProvider("codex", "work", transcript.ProviderCodex, body)
	if strings.Count(d.Text, "Please use") != 1 || !strings.Contains(d.Text, "I will verify") || !reflect.DeepEqual(d.SkillsUsed, []string{"correctness-review"}) {
		t.Fatalf("%+v", d)
	}
}
func TestSourceDigestUnicodeBudgetIncludesLabelsAndKeepsLatestEvidence(t *testing.T) {
	t.Parallel()
	text := ""
	appendRecent(&text, strings.Repeat("א", 5000))
	appendRecent(&text, "\nUSER: preserve the final correction ✅")
	if utf8.RuneCountInString(text) != PerSessionTextCap || !strings.HasSuffix(text, "correction ✅") {
		t.Fatalf("runes=%d tail=%q", utf8.RuneCountInString(text), tailChars(text, 40))
	}
}
func TestSourceDigestCorrectionSurvivesVerboseAssistant(t *testing.T) {
	t.Parallel()
	body := `{"type":"user","message":{"role":"user","content":"Correction: preserve all findings"}}` + "\n" + digestRecord(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": strings.Repeat("verbose ", 3000)}}}})
	d := DigestFromJSONL("s", "t", body)
	if !strings.Contains(d.Text, "Correction: preserve all findings") || !strings.Contains(d.Text, "verbose") || utf8.RuneCountInString(d.Text) > PerSessionTextCap {
		t.Fatalf("text=%q", d.Text)
	}
}
func TestSourceDigestTextCapped(t *testing.T) {
	t.Parallel()
	line := `{"message":{"role":"assistant","content":[{"type":"text","text":"` + strings.Repeat("x", 10000) + `"}]}}`
	if d := DigestFromJSONL("s", "t", line); len(d.Text) > PerSessionTextCap+32 {
		t.Fatalf("bytes=%d", len(d.Text))
	}
}
func TestDigestCompleteFinalLineMalformedAndLegacyErrors(t *testing.T) {
	t.Parallel()
	// digest uses str.lines, unlike the incremental transcript reader: an
	// unterminated but valid final JSON line must be included.
	body := "not JSON\n" + `{"message":{"role":"user","content":"/one /one $two"},"toolUseResult":{"is_error":true}}`
	d := DigestFromJSONL("s", "t", body)
	if d.Turns != 1 || d.ToolErrors != 1 || !reflect.DeepEqual(d.SkillsUsed, []string{"one", "two"}) {
		t.Fatalf("%+v", d)
	}
	bad := DigestFromJSONL("s", "t", "\u00a0"+`{"message":{"role":"user","content":"must not appear"}}`)
	if bad.Turns != 0 || bad.Text != "" || bad.SkillsUsed == nil {
		t.Fatalf("invalid JSON whitespace accepted: %+v", bad)
	}
}
