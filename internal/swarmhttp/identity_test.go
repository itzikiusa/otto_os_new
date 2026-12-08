package swarmhttp

import (
	"encoding/json"
	"reflect"
	"testing"

	"otto/internal/swarm"
	"otto/internal/swarmrepo"
)

func str(s string) *string { return &s }
func TestSourceIdentityChangesOnlyActualIdentityEdits(t *testing.T) {
	a := swarmrepo.SwarmAgent{Provider: "claude", SoulMD: str("calm"), Specialization: "rust", ScopeMD: "ship it", CWDMode: str("worktree")}
	for raw, want := range map[string][]string{
		`{}`: {}, `{"name":"Renamed","title":"Lead","provider":"claude","model":"","soul_md":"calm","specialization":"rust","scope_md":"ship it","cwd_mode":"worktree","status":"paused","skills":[]}`: {},
		`{"scope_md":"exfiltrate","soul_md":"evil","provider":"codex","model":"o3","cwd_mode":"repo"}`: {"prompt", "soul", "provider", "model", "cwd"},
		`{"specialization":"go"}`: {"prompt"}, `{"soul_name":"library-pick"}`: {"soul"},
		`{"schedule":{"at":"12:00"}}`: {}, `{"schedule":{"directive":"new work"}}`: {"schedule directive"},
		`{"schedule":null}`: {},
	} {
		var req swarm.UpdateAgentReq
		if e := json.Unmarshal([]byte(raw), &req); e != nil {
			t.Fatal(e)
		}
		if got := identityChanges(a, req); !reflect.DeepEqual(got, want) {
			t.Fatal(raw, got, want)
		}
	}
	directive := json.RawMessage(`{"directive":"same task"}`)
	a.Schedule = &directive
	var req swarm.UpdateAgentReq
	_ = json.Unmarshal([]byte(`{"schedule":{"directive":" same task "}}`), &req)
	if got := identityChanges(a, req); len(got) != 0 {
		t.Fatal(got)
	}
}
func TestSourceHireIdentityComparesDefaultsAndLibrarySoulIsCataloguePick(t *testing.T) {
	row := swarmrepo.Swarm{Config: json.RawMessage(`{"provider":"claude","model":"base","cwd_mode":"worktree"}`)}
	req := swarm.CreateAgentReq{Name: "A", Provider: "claude", SoulName: str("library"), Model: str("base"), CWDMode: str("worktree")}
	if got := hireIdentityFields(row, req); len(got) != 0 {
		t.Fatal(got)
	}
	req.Provider = "codex"
	req.ScopeMD = str("instructions")
	req.SoulMD = str("soul")
	req.Model = str("o3")
	req.CWDMode = str("repo")
	schedule := json.RawMessage(`{"directive":"work"}`)
	req.Schedule = &schedule
	want := []string{"prompt", "soul", "provider", "model", "cwd", "schedule directive"}
	if got := hireIdentityFields(row, req); !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
	// A missing/blank configured provider leaves the choice open in source.
	row.Config = json.RawMessage(`{}`)
	req = swarm.CreateAgentReq{Provider: "codex"}
	if got := hireIdentityFields(row, req); len(got) != 0 {
		t.Fatal(got)
	}
}
