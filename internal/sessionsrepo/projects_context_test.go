package sessionsrepo

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/swarmrepo"
)

func TestDefaultProjectContextUsesCanonicalSelectedProjectBeforeWrites(t *testing.T) {
	r, s := setup(t)
	ctx := context.Background()
	sw := swarmrepo.New(s)
	row, e := sw.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: "w1", Name: "private", CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	p, e := sw.CreateProject(ctx, swarmrepo.NewProject{SwarmID: row.ID, WorkspaceID: "w1", Name: "Canonical project", CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(map[string]string{"project_id": p.ID})
	v, e := r.ProjectContext(ctx, "w1", raw)
	if e != nil || v == nil || !strings.Contains(*v, "# Project: Canonical project") {
		t.Fatal(v, e)
	}
	for _, provider := range []string{"claude", "codex", "agy", "ssh"} {
		in := input()
		in.Provider = provider
		in.Meta = raw
		member, e := r.Create(ctx, in)
		if e != nil {
			t.Fatal(provider, e)
		}
		if string(member.Meta) != string(raw) {
			t.Fatal(member)
		}
	}
	in := input()
	in.WorkspaceID = "w2"
	in.Meta = raw
	if _, e = r.Create(ctx, in); e == nil || e.Error() != "forbidden: project belongs to a different workspace" {
		t.Fatal(e)
	}
	rows, e := r.ListAll(ctx)
	if e != nil || len(rows) != 4 {
		t.Fatal(rows, e)
	}
	// Explicit custom validators are not silently replaced by the default.
	custom := New(s, Validators{})
	if _, e = custom.ProjectContext(ctx, "w1", raw); e == nil || e.Error() != "internal: session project context resolver is not configured" {
		t.Fatal(e)
	}
	in = input()
	in.Meta = json.RawMessage(`{"network_profile_id":"still-unavailable"}`)
	if _, e = r.Create(ctx, in); e == nil || e.Error() != "internal: session network profile resolver is not configured" {
		t.Fatal(e)
	}
}
