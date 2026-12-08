package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const userLine = `{"type":"user","message":{"role":"user","content":"go"}}`
const endLine = `{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}}`
const notification = `<task-notification><task-id>a1</task-id><status>completed</status></task-notification>`

func TestSharedTurnOracleNotificationRules(t *testing.T) {
	for _, tt := range []struct {
		line string
		open bool
	}{{`{"type":"user","message":{"role":"user","content":"` + notification + `"}}`, true}, {`{"type":"queue-operation","operation":"enqueue","content":"` + notification + `"}`, true}, {`{"type":"queue-operation","operation":"remove","content":"` + notification + `"}`, false}, {`{"type":"attachment","content":{"text":"` + notification + `"}}`, false}, {`{"type":"system","content":"<task-notification>id=1</task-notification>"}`, false}} {
		text := userLine + "\n" + endLine + "\n" + tt.line + "\n"
		got := TailOpen("claude", text)
		if got == nil || *got != tt.open || ScanClaude(text).TailIsAssistantEndTurn == tt.open {
			t.Fatal(tt, got)
		}
	}
	for _, text := range []string{"", "{}\n", `{"isSidechain":true,"message":{"role":"assistant"}}`} {
		if TailOpen("claude", text) != nil {
			t.Fatal(text)
		}
	}
	if TailOpen("agy", userLine) != nil {
		t.Fatal("unknown provider manufactured state")
	}
}
func TestCodexOracleIgnoresStaleCompletionAndSubmitBaseline(t *testing.T) {
	event := func(kind, turn string, ordinal int) string {
		v := map[string]any{"type": "event_msg", "ordinal": ordinal, "payload": map[string]any{"type": kind, "turn_id": turn}}
		b, _ := json.Marshal(v)
		return string(b)
	}
	text := strings.Join([]string{event("task_started", "old", 1), event("task_started", "new", 2), event("task_complete", "old", 3)}, "\n")
	if got := TailOpen("codex", text); got == nil || !*got {
		t.Fatal(got)
	}
	if got := ScanCodex(text, 3); got.LatestTurn != nil {
		t.Fatal(got)
	}
	text += "\n" + event("turn_aborted", "new", 4)
	if got := TailOpen("codex", text); got == nil || *got {
		t.Fatal(got)
	}
	if CodexLastOrdinal(text) != 4 {
		t.Fatal("ordinal")
	}
}
func TestClaudeScanTasksPromptsAndFirstError(t *testing.T) {
	lines := []string{userLine, `{"type":"user","isMeta":true,"message":{"role":"user","content":"skill body"}}`, `{"toolUseResult":{"status":"async_launched","agentId":"a1","description":"worker"}}`, endLine, `{"type":"attachment","content":"` + notification + `","timestamp":"2026-01-01T00:00:00Z"}`, `{"toolUseResult":{"resumedAgentId":"a1"}}`, `{"toolUseResult":{"backgroundTaskId":"b1","command":"sleep"}}`, `{"toolUseResult":{"task_id":"b1","message":"Successfully stopped task: b1"}}`, `{"isApiErrorMessage":true,"isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":" first error "}]}}`, `{"isApiErrorMessage":true,"message":{"role":"assistant","content":[{"type":"text","text":"second error"}]}}`}
	scan := ScanClaude(strings.Join(lines, "\n"))
	if scan.UserTurns != 1 || scan.LastUserText == nil || *scan.LastUserText != "go" || scan.CompletedTurns != 1 || scan.APIError == nil || *scan.APIError != "first error" {
		t.Fatal(scan)
	}
	if len(scan.Pending) != 1 || scan.Pending[0].ID != "a1" || scan.Pending[0].Description != "resumed sub-agent" || scan.Notified["b1"] != "stopped" {
		t.Fatal(scan)
	}
	if _, ok := scan.Notified["a1"]; ok {
		t.Fatal("resume kept notification")
	}
	notes := FindTaskNotifications(`<task-notification><task-id>bad/id</task-id><status>failed</status><task-notification><task-id>x</task-id><status>weird</status>`)
	if !reflect.DeepEqual(notes, [][2]string{{"x", "completed"}}) {
		t.Fatal(notes)
	}
}
func TestIncrementalTurnTailsMatchWholeFileAndReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	tail := NewClaudeTail(path)
	if tail.Poll() != nil {
		t.Fatal("missing")
	}
	text := userLine + "\n" + endLine
	os.WriteFile(path, []byte(text), 0600)
	scan := tail.Poll()
	if scan == nil || !reflect.DeepEqual(*scan, ScanClaude(text)) {
		t.Fatal(scan)
	}
	file, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	file.WriteString("\n")
	file.Close()
	scan = tail.Poll()
	if scan == nil || scan.CompletedTurns != 1 {
		t.Fatal(scan)
	}
	replacement := filepath.Join(filepath.Dir(path), "new")
	os.WriteFile(replacement, []byte(userLine+"\n"), 0600)
	os.Rename(replacement, path)
	scan = tail.Poll()
	if scan == nil || scan.CompletedTurns != 0 || scan.UserTurns != 1 {
		t.Fatal(scan)
	}
	base := CurrentLen(path)
	offsetTail := ClaudeTailFromOffset(path, base)
	os.WriteFile(path, []byte("{}\n"), 0600)
	if got := offsetTail.Poll(); got == nil || got.CompletedTurns != 0 || got.UserTurns != 0 {
		t.Fatal(got)
	}
	codexPath := filepath.Join(t.TempDir(), "rollout.jsonl")
	os.WriteFile(codexPath, []byte(`{"ordinal":2,"type":"event_msg","payload":{"type":"task_started","turn_id":"t"}}`), 0600)
	ct := NewCodexTail(codexPath, 1)
	if got := ct.Poll(); got == nil || got.LatestTurn == nil || *got.LatestTurn != "t" {
		t.Fatal(got)
	}
}
