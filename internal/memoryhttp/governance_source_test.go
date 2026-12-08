package memoryhttp

import (
	"encoding/json"
	"otto/internal/memory"
	"strings"
	"testing"
)

func TestSourceGovernanceHTTPRoutes(t *testing.T) {
	f := privateFixture(t)
	w := f.req(t, "alice", "POST", "/api/v1/workspaces/ws/memories", bodyOf("private", "governed note"))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var m memory.Memory
	json.Unmarshal(w.Body.Bytes(), &m)
	base := "/api/v1/workspaces/ws/memory/" + m.ID
	for _, tc := range []struct {
		who, path, body string
		status          int
	}{{"bob", base + "/state", `{"state":"accepted"}`, 404}, {"viewer", base + "/state", `{"state":"accepted"}`, 403}, {"alice", base + "/state", `{"state":"SUGGESTED"}`, 400}, {"alice", base + "/state", `{"state":"suggested"}`, 200}, {"alice", "/api/v1/workspaces/other/memory/" + m.ID + "/state", `{"state":"accepted"}`, 403}, {"alice", base + "/split", `{"parts":[{"title":"one","body":"a"},{"title":"two","body":"b"}]}`, 200}, {"alice", "/api/v1/workspaces/ws/memory/import", `{"kind":"agents-md","content":"## Rule\n\nUse tests."}`, 200}, {"alice", "/api/v1/workspaces/ws/memory/merge", `{"ids":[],"title":"x","body":"y"}`, 400}} {
		w = f.req(t, tc.who, "POST", tc.path, tc.body)
		if w.Code != tc.status {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	w = f.req(t, "alice", "POST", base+"/forget", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var token struct {
		UndoToken string `json:"undo_token"`
	}
	json.Unmarshal(w.Body.Bytes(), &token)
	w = f.req(t, "alice", "POST", "/api/v1/workspaces/ws/memory/absent/forget/undo", `{"undo_token":"`+token.UndoToken+`"}`)
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.req(t, "alice", "POST", base+"/forget/undo", `{"undo_token":"`+token.UndoToken+`"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, path := range []string{base + "/state", base + "/forget", base + "/forget/undo", base + "/split", "/api/v1/workspaces/ws/memory/merge", "/api/v1/workspaces/ws/memory/import"} {
		if !Handles(path) {
			t.Fatal("host dispatcher misses", path)
		}
		w = f.req(t, "", "POST", path, "{}")
		if w.Code != 401 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	w = f.req(t, "viewer", "POST", base+"/state", `{`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "parse") {
		t.Fatal("JSON extraction precedes workspace role", w.Code, w.Body.String())
	}
}

func TestSourceGovernancePathNames(t *testing.T) {
	f := privateFixture(t)
	w := f.req(t, "alice", "POST", "/api/v1/workspaces/ws/memory/%ff/state", `{"state":"accepted"}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Invalid UTF-8 in `mid`") {
		t.Fatal("source path parameter diagnostic", w.Code, w.Body.String())
	}
}
