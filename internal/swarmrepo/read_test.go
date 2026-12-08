package swarmrepo

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/state"
	"strings"
	"testing"
)

func privateStore(t *testing.T) *state.Store {
	t.Helper()
	s, e := featureTemplate.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func insertSwarm(t *testing.T, s *state.Store, id, ws, created string) {
	t.Helper()
	_, e := s.Writer.Exec(`INSERT INTO swarms(id,workspace_id,name,description,preset_slug,status,config_json,max_total_runs,max_cost_usd,max_runtime_secs,max_attempts,run_started_at,pause_reason,created_by,created_at,updated_at) VALUES(?,?,?,'private',NULL,'paused','{"n":18446744073709551615}',9,1.25,90,4,'2016-12-31T23:59:60Z','private reason','u',?,?)`, id, ws, id, created, created)
	if e != nil {
		t.Fatal(e)
	}
}
func insertProject(t *testing.T, s *state.Store, id, swarm, created string, order int) {
	t.Helper()
	_, e := s.Writer.Exec(`INSERT INTO swarm_projects(id,swarm_id,workspace_id,name,description,repo_path,goal_md,story_id,skills_json,integration_branch,origin_channel,origin_chat,origin_thread,status,order_idx,created_by,created_at,updated_at) VALUES(?,?,'w',?,'','/private','private goal',NULL,'["private"]','private/branch','slack','chat','thread','active',?,'u',?,?)`, id, swarm, id, order, created, created)
	if e != nil {
		t.Fatal(e)
	}
}
func TestSourceReadOrderingTypedRowsAndExactNullableWire(t *testing.T) {
	s := privateStore(t)
	r := New(s)
	ctx := context.Background()
	insertSwarm(t, s, "old", "w", "2026-01-01T00:00:00Z")
	insertSwarm(t, s, "new", "w", "2026-02-01T00:00:00Z")
	insertSwarm(t, s, "foreign", "other", "2026-03-01T00:00:00Z")
	rows, e := r.ListSwarms(ctx, "w")
	if e != nil || len(rows) != 2 || rows[0].ID != "new" || rows[1].ID != "old" {
		t.Fatal(rows, e)
	}
	v := rows[0]
	if v.MaxAttempts != 4 || v.MaxCostUSD == nil || *v.MaxCostUSD != 1.25 || v.RunStartedAt == nil || v.RunStartedAt.RFC3339() != "2016-12-31T23:59:60+00:00" || string(v.Config) != `{"n":18446744073709551615}` {
		t.Fatal(v)
	}
	raw, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	var fields map[string]json.RawMessage
	if e = json.Unmarshal(raw, &fields); e != nil {
		t.Fatal(e)
	}
	if len(fields) != 16 || string(fields["preset_slug"]) != "null" || string(fields["max_attempts"]) != "4" {
		t.Fatal(string(raw))
	}
	insertProject(t, s, "later", "new", "2026-02-02T00:00:00Z", 1)
	insertProject(t, s, "earlier", "new", "2026-02-01T00:00:00Z", 1)
	insertProject(t, s, "first", "new", "2026-03-01T00:00:00Z", 0)
	insertProject(t, s, "unrelated", "old", "2026-01-01T00:00:00Z", -1)
	projects, e := r.ListProjects(ctx, "new")
	if e != nil || len(projects) != 3 || projects[0].ID != "first" || projects[1].ID != "earlier" || projects[2].ID != "later" {
		t.Fatal(projects, e)
	}
	project, e := r.GetProject(ctx, "earlier")
	if e != nil || project.OriginThread == nil || *project.OriginThread != "thread" || project.StoryID != nil || string(project.Skills) != `["private"]` {
		t.Fatal(project, e)
	}
	raw, e = json.Marshal(project)
	if e != nil {
		t.Fatal(e)
	}
	fields = nil
	_ = json.Unmarshal(raw, &fields)
	if len(fields) != 18 || string(fields["story_id"]) != "null" {
		t.Fatal(string(raw))
	}
	if !r.UsesStore(s) || r.UsesStore(privateStore(t)) || r.UsesStore(nil) || (&Repository{}).UsesStore(s) || (*Repository)(nil).UsesStore(s) {
		t.Fatal("selected-state identity")
	}
}
func TestSourceReaderFailsCorruptJSONTimestampAndPreservesNotFound(t *testing.T) {
	s := privateStore(t)
	r := New(s)
	ctx := context.Background()
	insertSwarm(t, s, "s", "w", "2026-01-01T00:00:00Z")
	insertProject(t, s, "p", "s", "2026-01-01T00:00:00Z", 0)
	for _, get := range []func() error{func() error { _, e := r.GetSwarm(ctx, "missing"); return e }, func() error { _, e := r.GetProject(ctx, "missing"); return e }} {
		var domain core.Error
		if e := get(); !errors.As(e, &domain) || domain.Kind != core.NotFound {
			t.Fatal(e)
		}
	}
	if _, e := s.Writer.Exec(`UPDATE swarms SET config_json='{"x":1e999}' WHERE id='s'`); e != nil {
		t.Fatal(e)
	}
	if _, e := r.ListSwarms(ctx, "w"); e == nil || !strings.Contains(e.Error(), "bad json column") {
		t.Fatal(e)
	}
	if _, e := s.Writer.Exec(`UPDATE swarm_projects SET updated_at='bad' WHERE id='p'`); e != nil {
		t.Fatal(e)
	}
	if _, e := r.GetProject(ctx, "p"); e == nil || !strings.Contains(e.Error(), "bad timestamp 'bad'") {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := r.ListProjects(ctx, "s"); e == nil {
		t.Fatal("reader ignored cancellation")
	}
}
