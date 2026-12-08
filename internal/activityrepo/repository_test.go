package activityrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	a "otto/internal/activitymodel"
	"otto/internal/core"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
)

func fixture(t *testing.T) (*Repo, *state.Store, map[string]string) {
	t.Helper()
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "otto.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	e = store.WithWrite(ctx, func(tx *sql.Tx) error {
		for _, user := range []string{"alice", "bob"} {
			if _, e := tx.Exec("INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES(?,?,?,?,0,'2026-01-01T00:00:00Z')", user, user, "x", user); e != nil {
				return e
			}
		}
		_, e := tx.Exec("INSERT INTO workspaces(id,name,root_path,created_at) VALUES('w','Workspace','/fixture','2026-01-01T00:00:00Z')")
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	sessions := sessionsrepo.New(store)
	ids := map[string]string{}
	for _, user := range []string{"alice", "bob"} {
		s, e := sessions.Create(ctx, sessionsrepo.NewSession{WorkspaceID: "w", Kind: sessionmodel.Agent, Provider: "fixture", Title: user, CWD: "/fixture", CreatedBy: user, Meta: json.RawMessage(`{}`)})
		if e != nil {
			t.Fatal(e)
		}
		ids[user] = s.ID
	}
	return New(store), store, ids
}
func p(s string) *string { return &s }
func TestTrailRoundTripNewestOrderingLimitCascadeAndCorruptPrivacyBoundary(t *testing.T) {
	r, store, ids := fixture(t)
	ctx := context.Background()
	detail := json.RawMessage(`{"private":{"value":3}}`)
	var last string
	for i := 0; i < 4; i++ {
		event, e := r.AppendTrail(ctx, NewTrail{SessionID: ids["alice"], WorkspaceID: "w", Source: a.TrailSourceUser, Kind: a.TrailKindPrompt, Level: a.TrailLevelInfo, Summary: string(rune('A' + i)), Detail: &detail})
		if e != nil {
			t.Fatal(e)
		}
		last = event.ID
	}
	list, e := r.ListTrail(ctx, ids["alice"], 2)
	if e != nil || len(list) != 2 || list[0].Summary != "C" || list[1].Summary != "D" {
		t.Fatalf("ordered newest tail=%+v %v", list, e)
	}
	all, e := r.ListTrail(ctx, ids["alice"], -1)
	if e != nil || len(all) != 4 {
		t.Fatalf("SQLite negative limit=%d %v", len(all), e)
	}
	other, e := r.ListTrail(ctx, ids["bob"], 100)
	if e != nil || len(other) != 0 {
		t.Fatalf("session trail leaked %v %v", other, e)
	}
	row, e := r.GetTrail(ctx, last)
	if e != nil || row.Detail == nil || string(*row.Detail) != string(detail) {
		t.Fatalf("detail=%+v %v", row, e)
	}
	_, e = r.GetTrail(ctx, "missing")
	var typed core.Error
	if !errors.As(e, &typed) || typed.Kind != core.NotFound {
		t.Fatalf("missing=%v", e)
	}
	if e = store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE agent_trail SET detail_json='invalid-json' WHERE id=?", last)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if _, e = r.GetTrail(ctx, last); e == nil {
		t.Fatal("corrupt trail detail silently discarded")
	}
	if e = store.WithWrite(ctx, func(tx *sql.Tx) error { _, e := tx.Exec("DELETE FROM sessions WHERE id=?", ids["alice"]); return e }); e != nil {
		t.Fatal(e)
	}
	all, e = r.ListTrail(ctx, ids["alice"], -1)
	if e != nil || len(all) != 0 {
		t.Fatalf("cascade=%+v %v", all, e)
	}
}
func TestTaskMergePreservesUserIdentityDropsOldAgentRowsAndClaimsNudgeOnce(t *testing.T) {
	r, _, ids := fixture(t)
	ctx := context.Background()
	sid := ids["alice"]
	user, e := r.InsertUserTask(ctx, sid, "w", "Fix the  Login BUG", p("private detail"))
	if e != nil {
		t.Fatal(e)
	}
	if user.Source != "user" || !user.NudgePending || user.Description == nil {
		t.Fatalf("board task=%+v", user)
	}
	first, e := r.ReplaceTasks(ctx, sid, "w", []NewTask{{ExtID: p("native-1"), Title: "fix the login bug", Status: a.TaskStatusInProgress}, {ExtID: p("old-agent"), Title: "old", Status: a.TaskStatusPending}})
	if e != nil || len(first) != 2 || first[0].ID != user.ID || first[0].Source != "user" {
		t.Fatalf("adopt board row=%+v %v", first, e)
	}
	next, e := r.ReplaceTasks(ctx, sid, "w", []NewTask{{ExtID: p("new-native"), Title: "new", Status: a.TaskStatusCompleted}})
	if e != nil || len(next) != 2 || next[1].ID != user.ID || next[1].Position != 1 {
		t.Fatalf("user survivor=%+v %v", next, e)
	}
	status := a.TaskStatusCompleted
	up, e := r.UpsertTask(ctx, sid, "w", "native-1", nil, &status)
	if e != nil || len(up) != 2 || up[1].ID != user.ID || up[1].Status != status {
		t.Fatalf("incremental native identity=%+v %v", up, e)
	}
	var wg sync.WaitGroup
	wins := make(chan bool, 8)
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); won, e := r.ClaimNudge(ctx, user.ID); wins <- won; errs <- e }()
	}
	wg.Wait()
	close(wins)
	close(errs)
	count := 0
	for won := range wins {
		if won {
			count++
		}
	}
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	if count != 1 {
		t.Fatalf("nudge claimed %d times", count)
	}
	pending, e := r.PendingNudges(ctx, nil)
	if e != nil || len(pending) != 0 {
		t.Fatalf("claimed still queued %+v %v", pending, e)
	}
	if e = r.UnclaimNudge(ctx, user.ID); e != nil {
		t.Fatal(e)
	}
	pending, e = r.PendingNudges(ctx, &sid)
	if e != nil || len(pending) != 1 || pending[0].TaskID != user.ID {
		t.Fatalf("unclaim=%+v %v", pending, e)
	}
	if e = r.MarkNudged(ctx, user.ID); e != nil {
		t.Fatal(e)
	}
	tasks, e := r.ListTasks(ctx, sid)
	if e != nil || tasks[1].NudgePending || tasks[1].NudgedAt == nil {
		t.Fatalf("nudged=%+v %v", tasks, e)
	}
}
func TestActivitySummaryOwnerPrivacyAndPruneNewestPerSession(t *testing.T) {
	r, _, ids := fixture(t)
	ctx := context.Background()
	for _, owner := range []string{"alice", "bob"} {
		if _, e := r.ReplaceTasks(ctx, ids[owner], "w", []NewTask{{Title: owner, Status: a.TaskStatusInProgress}}); e != nil {
			t.Fatal(e)
		}
		for range 3 {
			if _, e := r.AppendTrail(ctx, NewTrail{SessionID: ids[owner], WorkspaceID: "w", Source: a.TrailSourceAgent, Kind: a.TrailKindTool, Level: a.TrailLevelInfo, Summary: "private-" + owner}); e != nil {
				t.Fatal(e)
			}
		}
	}
	own, e := r.WorkspaceSummaryForUser(ctx, "w", "alice")
	if e != nil || len(own) != 1 || own[0].SessionID != ids["alice"] || own[0].Total != 1 || own[0].InProgress == nil || *own[0].InProgress != "alice" || own[0].LastTS == nil {
		t.Fatalf("private summary=%+v %v", own, e)
	}
	all, e := r.WorkspaceSummary(ctx, "w")
	if e != nil || len(all) != 2 {
		t.Fatalf("admin summary=%+v %v", all, e)
	}
	removed, e := r.PruneTrail(ctx, 1, nil)
	if e != nil || removed != 4 {
		t.Fatalf("prune=%d %v", removed, e)
	}
	for _, sid := range ids {
		trail, e := r.ListTrail(ctx, sid, -1)
		if e != nil || len(trail) != 1 {
			t.Fatalf("kept=%+v %v", trail, e)
		}
	}
}
