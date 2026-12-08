package projectsrepo_test

import (
	"encoding/json"
	"otto/internal/projectsrepo"
	"strings"
	"testing"
)

func TestSourceProjectTypedDTORequiresExactFieldsAndKinds(t *testing.T) {
	raw := `{"id":"p","workspace_id":"w","name":"n","description":"","goal_md":"","instructions_md":"","references":[],"memory_md":"","decisions_md":"","artifacts":[],"status":"active","context_version":1,"created_by":"u","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`
	var p projectsrepo.Project
	if e := json.Unmarshal([]byte(raw), &p); e != nil || p.ID != "p" || p.SwarmID != nil || p.RepoPath != nil {
		t.Fatal(p, e)
	}
	for _, bad := range []string{strings.Replace(raw, `"references":[],`, "", 1), strings.Replace(raw, `"context_version":1`, `"context_version":1.0`, 1), strings.Replace(raw, `"artifacts":[]`, `"artifacts":null`, 1), strings.Replace(raw, `"name":"n"`, `"Name":"n"`, 1), strings.Replace(raw, `"name":"n"`, `"name":"n","name":"n"`, 1)} {
		if e := json.Unmarshal([]byte(bad), &p); e == nil {
			t.Fatal("invalid source Project decoded", bad)
		}
	}
}
func TestSourceProjectInputDefaultsSequenceAndUnknownIgnoredAny(t *testing.T) {
	for _, raw := range []string{`{"name":"n"}`, `["n"]`, `{"name":"n","unknown":"\ud800"}`} {
		var p projectsrepo.ProjectInput
		if e := json.Unmarshal([]byte(raw), &p); e != nil || p.Name != "n" || p.Status != "active" || p.References == nil || p.Artifacts == nil {
			t.Fatal(p, e)
		}
	}
	for _, raw := range []string{`{}`, `{"name":"n","status":null}`, `{"name":"n","references":null}`, `{"name":"n","name":"m"}`, `{"name":"n","repo_path":2}`} {
		var p projectsrepo.ProjectInput
		if e := json.Unmarshal([]byte(raw), &p); e == nil {
			t.Fatal("invalid source input decoded", raw)
		}
	}
}
