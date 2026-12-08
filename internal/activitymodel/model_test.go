package activitymodel

import (
	"encoding/json"
	"testing"
)

func TestSourceEnumsParseAliasesButWireRejectsTaskAliases(t *testing.T) {
	for _, value := range []string{"user", "agent", "otto"} {
		if _, ok := ParseTrailSource(value); !ok {
			t.Fatal(value)
		}
	}
	for _, value := range []string{"session", "prompt", "skill", "command", "tool", "file", "web", "task", "note", "other"} {
		if _, ok := ParseTrailKind(value); !ok {
			t.Fatal(value)
		}
	}
	for _, value := range []string{"info", "warn", "error"} {
		if _, ok := ParseTrailLevel(value); !ok {
			t.Fatal(value)
		}
	}
	for value, want := range map[string]TaskStatus{"done": TaskStatusCompleted, "canceled": TaskStatusCancelled, "in_progress": TaskStatusInProgress} {
		got, ok := ParseTaskStatus(value)
		if !ok || got != want {
			t.Fatalf("%s=>%v %v", value, got, ok)
		}
	}
	var status TaskStatus
	if json.Unmarshal([]byte(`"done"`), &status) == nil {
		t.Fatal("wire accepted a storage-parse alias")
	}
}
func TestChronoTrailAndTaskDefaultsAndCloneOwnership(t *testing.T) {
	raw := []byte(`{"id":"event","session_id":"s","workspace_id":"w","ts":"2016-12-31T23:59:60.5Z","source":"agent","kind":"tool","level":"warn","summary":"Summary","detail":{"nested":true}}`)
	var row TrailEvent
	if e := json.Unmarshal(raw, &row); e != nil {
		t.Fatal(e)
	}
	if !row.TS.LeapSecond() {
		t.Fatal("trail silently narrowed leap timestamp")
	}
	cloned := row.Clone()
	(*cloned.Detail)[0] = '['
	if string(*row.Detail) != `{"nested":true}` {
		t.Fatal("clone aliases structured detail")
	}
	var task AgentTask
	if e := json.Unmarshal([]byte(`{"id":"task","session_id":"s","workspace_id":"w","title":"Task","status":"pending","position":0,"created_at":"+10000-01-01T00:00:00Z","updated_at":"2016-12-31T23:59:60Z"}`), &task); e != nil {
		t.Fatal(e)
	}
	if task.Source != "agent" || task.NudgePending || task.NudgedAt != nil {
		t.Fatalf("source defaults=%+v", task)
	}
	if _, e := json.Marshal(task); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{`{}`, `{"source":null}`, `{"ts":null}`} {
		var event TrailEvent
		if json.Unmarshal([]byte(bad), &event) == nil {
			t.Fatalf("accepted missing/null source required fields %s", bad)
		}
	}
}
