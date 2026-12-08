package daemon

import (
	"context"
	"database/sql"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestIntegratedPersistedThreadFlowRunReads(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "otto.db")
	open := func() *bootFixture {
		store, err := state.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		options := privateFixtureBootOptions(t)
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			store.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		options.apiOrigin = "http://" + listener.Addr().String()
		app, err := newApplication(ctx, store, options)
		if err != nil {
			store.Close()
			t.Fatal(err)
		}
		return &bootFixture{app: app, store: store, options: options}
	}
	f := open()
	closeFixture := func() {
		if f == nil {
			return
		}
		f.app.Close()
		if err := f.store.Close(); err != nil {
			t.Error(err)
		}
		f = nil
	}
	defer closeFixture()

	owner, ownerToken := seedAccount(t, f, "flow-run-owner", true)
	viewer, viewerToken := seedAccount(t, f, "flow-run-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "flow-run-outsider", false)
	noGrant, noGrantToken := seedAccount(t, f, "flow-run-no-grant", false)
	repo := workspaces.New(f.store)
	owned, err := repo.Create(ctx, "Retained Flow history", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := repo.Create(ctx, "Another Workspace", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	empty, err := repo.Create(ctx, "Empty Flow history", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{viewer.ID, outsider.ID} {
		if err := f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Agents, Capability: access.View}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{viewer.ID, noGrant.ID} {
		if err := repo.SetMember(ctx, owned.ID, id, workspaces.Viewer); err != nil {
			t.Fatal(err)
		}
	}

	// Predecessor-format persisted records. Neither this fixture nor the read
	// routes boot a Thread Flow runner or invoke a configured provider.
	const baseAt = "2026-12-04T03:02:00+00:00"
	const sameAt = "2026-12-05T03:02:00+00:00"
	const priorConfig = `{"default_step_budget_secs":600,"instructions":"saved config","roles":{"planner":{"model":"saved-model"}}}`
	err = f.store.WithWrite(ctx, func(tx *sql.Tx) error {
		const statement = `INSERT INTO thread_flow_runs(id,workspace_id,root_session_id,preset_id,preset_name,title,prompt,cwd,status,
			current_step_id,config_json,external_links_json,skills_json,instructions,context_digest_json,metrics_json,
			summary_markdown,comparison_json,created_by,created_at,updated_at,finished_at)
			VALUES(?,?,?,'feature-implementation','Stored preset',?,'saved prompt','/fixture/workspace',?,?,?,
			 '["saved-reference"]','["saved-skill"]','saved run instructions','{"file_count":5}','{"tokens_in":17}',
			 'Saved summary',?, ?,?,?,?)`
		comparison := `[{"metric":null,"baseline":null,"after":10,"improved":null}]`
		if _, err := tx.ExecContext(ctx, statement, "flow-z", owned.ID, "root-thread", "Saved completed run", "completed",
			"step-a", priorConfig, comparison, owner.ID, sameAt, sameAt, sameAt); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, statement, "flow-a", owned.ID, "root-thread", "Saved running run", "running",
			nil, "{}", nil, owner.ID, sameAt, sameAt, nil); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, statement, "flow-x", owned.ID, nil, "Older paused run", "paused",
			nil, "{}", nil, owner.ID, baseAt, baseAt, nil); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, statement, "flow-foreign", foreign.ID, "root-thread", "Foreign prompt must not leak", "completed",
			nil, "{}", nil, owner.ID, sameAt, sameAt, sameAt); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, statement, "flow-scratch", workspaces.ScratchWorkspaceID, nil, "Scratch run", "paused",
			nil, "{}", nil, owner.ID, baseAt, baseAt, nil); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO thread_flow_steps(id,run_id,step_key,title,step_order,status,delegated_to_ai,started_at)
			VALUES ('step-b','flow-z','review','Saved review',2,'skipped',0,NULL),
			 ('step-a','flow-z','plan','Saved plan',1,'completed',1,?),
			 ('foreign-step','flow-foreign','plan','Wrong workspace',1,'completed',0,?)`, baseAt, baseAt); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO thread_flow_tasks(id,run_id,seq,title,status,owned_files_json,required_skills_json,skill_checks_json,created_at,updated_at)
			VALUES('task-b','flow-z',2,'Saved second task','pending','[]','[]','[]',?,?),
			 ('task-a','flow-z',1,'Saved first task','done','["src/local.go"]','["saved-skill"]',
			 '[{"skill":"saved-skill","passed":true}]',?,?)`, baseAt, baseAt, baseAt, baseAt); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO thread_flow_questions(id,run_id,task_id,question,options_json,status,blocking,created_at)
			VALUES('question-b','flow-z',NULL,'Saved follow-up','[]','open',1,?),
			 ('question-a','flow-z','task-a','Saved question','["one","two"]','answered_user',0,?)`, baseAt, baseAt); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO thread_flow_findings(id,run_id,round,lens,severity,title,line_start,claim,fingerprint,status,created_at,updated_at)
			VALUES('finding-b','flow-z',2,'tests','minor','Saved follow-up finding',NULL,'Synthetic claim','fixture-b','reverified',?,?),
			 ('finding-a','flow-z',1,'tests','major','Saved finding','L12-15','Synthetic claim','fixture-a','verified',?,?)`, baseAt, baseAt, baseAt, baseAt); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO thread_flow_agents(id,run_id,role,label,provider,session_id,status,started_at,last_heartbeat_at)
			VALUES('agent-b','flow-z','plan_reviewer','Saved reviewer','fixture-provider',NULL,'done',?,?),
			 ('agent-a','flow-z','planner','Saved planner','fixture-provider','retained-child-thread','done',?,?)`, sameAt, sameAt, baseAt, sameAt); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO thread_flow_events(run_id,kind,payload_json,created_at)
			VALUES('flow-a','run','{}',?)`, sameAt); err != nil {
			return err
		}
		// Enough actual persisted rows to prove the cap, using one fixture INSERT.
		_, err := tx.ExecContext(ctx, `WITH RECURSIVE nums(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM nums WHERE n<501)
			INSERT INTO thread_flow_runs(id,workspace_id,preset_id,preset_name,title,prompt,cwd,status,config_json,created_by,created_at,updated_at)
			SELECT printf('count-%04d',n),?,'feature-implementation','Saved','Bounded fixture','local','/fixture','completed','{}',?,?,? FROM nums`,
			foreign.ID, owner.ID, baseAt, baseAt)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	ownedHistory := "/api/v1/workspaces/" + owned.ID + "/thread-flows"
	foreignHistory := "/api/v1/workspaces/" + foreign.ID + "/thread-flows"
	const runPath = "/api/v1/thread-flows/flow-z"
	read := func(route, token string, wanted int, configure func(*http.Request)) map[string]any {
		t.Helper()
		response := call(t, f.app.handler, "GET", route, "", token, configure)
		status(t, response, wanted)
		if wanted != http.StatusOK {
			return nil
		}
		return jsonBody(t, response)
	}
	ids := func(value any) []string {
		t.Helper()
		items, ok := value.([]any)
		if !ok {
			t.Fatalf("expected a JSON array, got %T %v", value, value)
		}
		out := []string{}
		for _, item := range items {
			out = append(out, item.(map[string]any)["id"].(string))
		}
		return out
	}
	assertIDs := func(value any, want ...string) {
		t.Helper()
		if want == nil {
			want = []string{}
		}
		if got := ids(value); !reflect.DeepEqual(got, want) {
			t.Fatal(got, want)
		}
	}

	// This first normal GET is the causal selector. LIST+CRUD does not mount
	// the history route even though these predecessor rows already exist.
	list := read(ownedHistory, viewerToken, http.StatusOK, nil)
	assertIDs(list["runs"], "flow-z", "flow-a", "flow-x")
	assertIDs(read(ownedHistory+"?session_id=root-thread&status=completed&limit=1", viewerToken, 200, nil)["runs"], "flow-z")
	assertIDs(read(ownedHistory+"?limit=0", viewerToken, 200, nil)["runs"])
	assertIDs(read(ownedHistory+"?session_id=foreign-thread", viewerToken, 200, nil)["runs"])
	assertIDs(read("/api/v1/workspaces/"+empty.ID+"/thread-flows", ownerToken, 200, nil)["runs"])
	if got := ids(read(foreignHistory, ownerToken, 200, nil)["runs"]); len(got) != 50 || got[0] != "flow-foreign" || got[1] != "count-0501" {
		t.Fatal("default limit or ordered keys changed")
	}
	if got := ids(read(foreignHistory+"?limit=1000", ownerToken, 200, nil)["runs"]); len(got) != 500 || got[499] != "count-0003" {
		t.Fatal("capped limit or deterministic tie order changed", len(got))
	}
	for _, query := range []string{"?limit=-1", "?limit=", "?limit=4294967296", "?limit=3&limit=2",
		"?status=canceled", "?status=completed&status=failed", "?session_id=a&session_id=b"} {
		read(ownedHistory+query, viewerToken, 400, nil)
	}
	read(ownedHistory, "", 401, nil)
	read(ownedHistory, outsiderToken, 403, nil)
	read(ownedHistory, noGrantToken, 403, nil)
	read(foreignHistory, viewerToken, 403, nil)
	read("/api/v1/workspaces/scr%61tch/thread-flows", ownerToken, 404, nil)

	detail := read(runPath+"?workspace_id="+owned.ID, viewerToken, 200, nil)
	if len(detail) != 6 || !reflect.DeepEqual(detail["run"], list["runs"].([]any)[0]) {
		t.Fatal("detail header differs from the persisted list DTO", detail)
	}
	header := detail["run"].(map[string]any)
	config := header["config"].(map[string]any)
	metrics := header["metrics"].(map[string]any)
	comparison := header["comparison"].([]any)[0].(map[string]any)
	if header["workspace_id"] != owned.ID || header["root_session_id"] != "root-thread" || header["created_by"] != owner.ID ||
		header["finished_at"] != "2026-12-05T03:02:00Z" || header["prompt"] != "saved prompt" ||
		header["context_digest"].(map[string]any)["file_count"] != float64(5) ||
		config["default_step_budget_secs"] != float64(600) || config["instructions"] != "saved config" ||
		metrics["tokens_in"] != float64(17) || metrics["tokens_out"] != float64(0) || metrics["resources"] != nil ||
		comparison["baseline"] != "" || comparison["after"] != float64(10) || comparison["delta"] != "" ||
		comparison["improved"] != false || comparison["unit"] != nil {
		t.Fatal(header)
	}
	assertIDs(detail["steps"], "step-a", "step-b")
	assertIDs(detail["tasks"], "task-a", "task-b")
	assertIDs(detail["questions"], "question-a", "question-b")
	assertIDs(detail["findings"], "finding-a", "finding-b")
	assertIDs(detail["agents"], "agent-a", "agent-b")
	if detail["steps"].([]any)[0].(map[string]any)["delegated_to_ai"] != true ||
		detail["questions"].([]any)[0].(map[string]any)["blocking"] != false ||
		detail["findings"].([]any)[0].(map[string]any)["line_start"] != float64(12) ||
		detail["agents"].([]any)[0].(map[string]any)["session_id"] != "retained-child-thread" {
		t.Fatal("persisted child detail was altered", detail)
	}
	check := detail["tasks"].([]any)[0].(map[string]any)["skill_checks"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(check, map[string]any{"skill": "saved-skill", "kind": nil, "passed": true, "detail": nil}) {
		t.Fatal("skill check optional fields changed", check)
	}
	active := read("/api/v1/thread-flows/flow-a", viewerToken, 200, nil)
	if row := active["run"].(map[string]any); row["status"] != "running" || row["finished_at"] != nil || row["comparison"] != nil {
		t.Fatal("GET settled or changed a saved running flow", row)
	}
	for _, key := range []string{"steps", "tasks", "questions", "findings", "agents"} {
		assertIDs(active[key])
	}
	read(runPath+"?workspace_id="+foreign.ID, ownerToken, 403, nil)
	read(runPath, outsiderToken, 403, nil)
	read(runPath, noGrantToken, 403, nil)
	read(runPath, "", 401, nil)
	read("/api/v1/thread-flows/flow-foreign?workspace_id="+owned.ID, viewerToken, 403, nil)
	read("/api/v1/thread-flows/flow-scratch", viewerToken, 403, nil)
	read("/api/v1/thread-flows/missing-flow-id", viewerToken, 404, nil)
	pinned := func(r *http.Request) {
		actor := auth.Context{EffectiveUser: owner, MCPScope: &auth.MCPScope{WorkspaceID: &foreign.ID}}
		*r = *r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, actor))
	}
	read(runPath, ownerToken, 403, pinned)
	read(ownedHistory, ownerToken, 403, pinned)
	share := func(r *http.Request) {
		actor := auth.Context{EffectiveUser: owner, Scope: &auth.SessionScope{}}
		*r = *r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, actor))
	}
	read(runPath, ownerToken, 403, share)
	head := call(t, f.app.handler, "HEAD", runPath, "", viewerToken, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal("HEAD response shape changed")
	}
	persisted := func() {
		t.Helper()
		var events, presets int
		if err := f.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM thread_flow_events").Scan(&events); err != nil || events != 1 {
			t.Fatal("GET wrote a Thread Flow event", err, events)
		}
		if err := f.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM thread_flow_presets").Scan(&presets); err != nil || presets != 0 {
			t.Fatal("GET seeded or modified presets", err, presets)
		}
	}
	persisted()
	closeFixture()
	f = open()
	if got := read(ownedHistory, viewerToken, 200, nil); !reflect.DeepEqual(got, list) {
		t.Fatal("history changed after cold reopen")
	}
	if got := read(runPath, viewerToken, 200, nil); !reflect.DeepEqual(got, detail) {
		t.Fatal("snapshot or child linkage changed after cold reopen")
	}
	if got := read("/api/v1/thread-flows/flow-a", viewerToken, 200, nil); !reflect.DeepEqual(got, active) {
		t.Fatal("saved running state changed after cold reopen")
	}
	persisted()
}
