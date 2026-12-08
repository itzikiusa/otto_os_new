package designassist

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/core"
	"otto/internal/identity"
	"strings"
	"testing"
	"unicode/utf8"
)

func seedAssistWorkspace(t *testing.T, o Options) {
	t.Helper()
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('u','u','fixture','User',0,'2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','W','` + strings.ReplaceAll(t.TempDir(), "'", "''") + `','2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','u','editor')`} {
		if _, e := o.Store.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
}
func TestStartAssistClosedActualRunnerFailsTruthfullyAndJoins(t *testing.T) {
	o := privateRuntimeOptions(t)
	seedAssistWorkspace(t, o)
	r, e := New(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	if e = o.Runs.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	a := graphArtifact(t, o.Design, "w", "Hero", "<p>base</p>")
	turn, e := r.Start(context.Background(), identity.User{ID: "u"}, a.Artifact.ID, AssistRequest{Prompt: "Refine the hero", Provider: ptr("claude")})
	if e != nil || turn.Status != "failed" || turn.Error == nil || !strings.Contains(*turn.Error, "closed") || turn.SessionID != nil || turn.VersionID != nil || turn.FinishedAt == nil {
		t.Fatal(turn, e)
	}
	if e = r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if r.registry.busyOf(a.Artifact.ID) != nil {
		t.Fatal("claim leaked")
	}
	var sessions int
	if e = o.Store.Reader.QueryRow(`SELECT count(*) FROM sessions`).Scan(&sessions); e != nil || sessions != 0 {
		t.Fatal("closed runner created session", sessions, e)
	}
	fresh, e := o.Design.Store().RequireArtifact(context.Background(), a.Artifact.ID)
	if e != nil || fresh.HeadVersionID == nil || *fresh.HeadVersionID != a.Version.ID {
		t.Fatal(fresh, e)
	}
	versions, e := o.Design.Store().ListVersions(context.Background(), a.Artifact.ID, nil, 100, 0)
	if e != nil || len(versions) != 1 {
		t.Fatal(versions, e)
	}
	b, e := os.ReadFile(*o.Design.WorkFile(fresh))
	if e != nil || string(b) != "<p>base</p>" {
		t.Fatal(string(b), e)
	}
	entries, e := os.ReadDir(o.Temps.Standard)
	if e != nil || len(entries) != 0 {
		t.Fatal("done marker retained", entries, e)
	}
}
func TestStartSourceSemanticOrderAndBounds(t *testing.T) {
	o := privateRuntimeOptions(t)
	r, e := New(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	for _, q := range []AssistRequest{{Prompt: " "}, {Prompt: "valid", Mode: ptr("paint")}, {Prompt: "valid", Selection: json.RawMessage(`[]`)}} {
		_, e = r.Start(context.Background(), identity.User{ID: "u"}, "missing", q)
		contextKind(t, e, core.Invalid)
	}
	p, e := cleanPrompt("  " + strings.Repeat("界", 8001) + "  ")
	if e != nil || utf8.RuneCountInString(p) != 8000 || strings.HasSuffix(p, "…") {
		t.Fatal(utf8.RuneCountInString(p), e)
	}
	if got, e := cleanSelection(json.RawMessage(`null`)); e != nil || got != nil {
		t.Fatal(string(got), e)
	}
	if got, e := cleanSelection(json.RawMessage(`{"node":"hero"}`)); e != nil || string(got) != `{"node":"hero"}` {
		t.Fatal(string(got), e)
	}
	if _, e = cleanSelection(json.RawMessage(`{"value":"` + strings.Repeat("x", 4096) + `"}`)); e == nil {
		t.Fatal("oversize selection")
	}
}
