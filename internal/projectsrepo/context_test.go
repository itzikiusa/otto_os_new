package projectsrepo_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/projectsrepo"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"otto/internal/workspaces"
)

func projectFixture(t *testing.T) (*state.Store, swarmrepo.SwarmProject) {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	u, e := identity.New(s).Create(ctx, "project-context-fixture", "fixture", "Person", true)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(s).Create(ctx, "private-project", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	r := swarmrepo.New(s)
	sw, e := r.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: ws.ID, Name: "fixture", CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	goal := "A real goal"
	path := "/outside/workspace/source-reference"
	p, e := r.CreateProject(ctx, swarmrepo.NewProject{SwarmID: sw.ID, WorkspaceID: ws.ID, Name: "Source project", Description: "Description", GoalMD: &goal, RepoPath: &path, CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	return s, p
}
func TestCanonicalSharedProjectContextAndMarkdown(t *testing.T) {
	s, p := projectFixture(t)
	ctx := context.Background()
	_, e := s.Writer.ExecContext(ctx, `UPDATE swarm_projects SET instructions_md='Instructions',references_json='["https://private.invalid/reference","/never-read-this"]',memory_md='Memory',decisions_md='Decisions',artifacts_json='["artifact-ref"]',context_version=7 WHERE id=?`, p.ID)
	if e != nil {
		t.Fatal(e)
	}
	r := projectsrepo.New(s)
	row, e := r.Get(ctx, p.ID)
	if e != nil {
		t.Fatal(e)
	}
	if row.SwarmID == nil || *row.SwarmID != p.SwarmID || row.ContextVersion != 7 || len(row.References) != 2 {
		t.Fatal(row)
	}
	want := "# Project: Source project\n\nProject ID: " + p.ID + "\nContext version: 7\n\n## Description\n\nDescription\n\n## Goal\n\nA real goal\n\n## Instructions\n\nInstructions\n\n## Project memory\n\nMemory\n\n## Decisions\n\nDecisions\n\nRepository reference: /outside/workspace/source-reference\n\n## References\n\n- https://private.invalid/reference\n- /never-read-this\n\n## Artifacts\n\n- artifact-ref\n"
	if got := row.ContextMarkdown(); got != want {
		t.Fatalf("markdown=%q want=%q", got, want)
	}
	raw, _ := json.Marshal(map[string]any{"project_id": p.ID})
	got, e := r.Context(ctx, p.WorkspaceID, raw)
	if e != nil || got == nil || *got != want {
		t.Fatal(got, e)
	}
	_, e = s.Writer.ExecContext(ctx, `UPDATE swarm_projects SET swarm_id=NULL WHERE id=?`, p.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e = r.Get(ctx, p.ID)
	if e != nil || row.SwarmID != nil {
		t.Fatal("common project excluded", row, e)
	}
	got, e = r.Context(ctx, p.WorkspaceID, raw)
	if e != nil || got == nil {
		t.Fatal(got, e)
	}
}
func TestProjectContextRejectsForeignMissingMalformedWithoutReferenceIO(t *testing.T) {
	s, p := projectFixture(t)
	r := projectsrepo.New(s)
	ctx := context.Background()
	for _, raw := range []string{`{}`, `null`, `[]`, `{"project_id":null}`} {
		v, e := r.Context(ctx, p.WorkspaceID, json.RawMessage(raw))
		if e != nil || v != nil {
			t.Fatal(raw, v, e)
		}
	}
	for _, raw := range []string{`{"project_id":1}`, `{"project_id":"  "}`, `{"project_id":false}`} {
		_, e := r.Context(ctx, p.WorkspaceID, json.RawMessage(raw))
		var problem core.Error
		if !errors.As(e, &problem) || problem.Kind != core.Invalid {
			t.Fatal(raw, e)
		}
	}
	raw, _ := json.Marshal(map[string]any{"project_id": p.ID})
	_, e := r.Context(ctx, "another-workspace", raw)
	if e == nil || e.Error() != "forbidden: project belongs to a different workspace" {
		t.Fatal(e)
	}
	if _, e = r.Get(ctx, "missing"); e == nil || e.Error() != "not found: project" {
		t.Fatal(e)
	}
	_, e = s.Writer.ExecContext(ctx, `UPDATE swarm_projects SET references_json='["\ud800"]' WHERE id=?`, p.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Get(ctx, p.ID); e == nil || !strings.Contains(e.Error(), "project list:") {
		t.Fatal(e)
	}
}
func TestProjectMarkdownSourceByteCapPreservesUTF8AndSavedText(t *testing.T) {
	p := projectsrepo.Project{ID: "fixture", Name: "Name", Description: strings.Repeat("界", 30000)}
	got := p.ContextMarkdown()
	if len(got) >= 65536 || !strings.HasSuffix(got, "\n\n[Project context shortened; open the project for the full saved content.]\n") || p.Description != strings.Repeat("界", 30000) {
		t.Fatal(len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatal("invalid UTF8 projection")
	}
}
