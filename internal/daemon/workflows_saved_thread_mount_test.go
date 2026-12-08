package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/telemetry"
	"otto/internal/workflows"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegratedSavedWorkflowRetryPreservesThreadConversation(t *testing.T) {
	verifySavedWorkflowRetry(t, "", false)
}

func TestIntegratedInstalledWorkflowReplayCheckpointScope(t *testing.T) {
	activation := os.Getenv("OTTO_TEST_WORKFLOW_REPLAY_ACTIVATION")
	if activation == "" {
		t.Skip("requires the assigned exact Workflows and Threads activation")
	}
	if !filepath.IsAbs(activation) {
		t.Fatal("activation path must be absolute")
	}
	ui := spa.NewFirstPartyPluginUI(activation)
	for slug, digest := range map[string]string{
		"workflows": "8b91907277e66f17c240f8edfb1c1dad9ae09700a6f7a90d3d9e888872b4d3cc",
		"threads":   "ea5c0f9f938869049695b36de9e75ccd0075d0e35675a27ebf0dc9945915ddbd",
	} {
		selected, ok := ui.ResolveActive(slug)
		if !ok || selected.Version != "v0.9.6-rc.1" || selected.Worker.SHA256 != digest {
			t.Fatalf("unexpected %s activation", slug)
		}
	}
	t.Run("native", func(t *testing.T) { verifySavedWorkflowRetry(t, "", true) })
	t.Run("installed", func(t *testing.T) { verifySavedWorkflowRetry(t, activation, true) })
}

func verifySavedWorkflowRetry(t *testing.T, activation string, downstream bool) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	path := filepath.Join(root, "otto.db")
	const stamp = "2025-12-01T00:00:00Z"
	const graph = `{"nodes":[{"id":"source","kind":"agent_prompt","params":{"prompt":"never rerun this saved step"}},{"id":"finish","kind":"log"}],"edges":[{"id":"a","source":"source","target":"finish"}]}`
	const thread = `{"thread_id":"saved-step-thread","runner":"threads","provider":"codex","model":"fixture-model","start_ordinal":3,"turns":1,"usage":{},"digest":{"turns":1,"last_answer_excerpt":"retained fixture digest"}}`
	const nodes = `[{"node_id":"source","status":"success","thread":` + thread + `},{"node_id":"finish","status":"error"}]`
	definition, oldNodes := graph, nodes
	if downstream {
		definition = `{"nodes":[{"id":"source","kind":"agent_prompt","params":{"prompt":"never rerun this saved step"}},{"id":"finish","kind":"log"},{"id":"loop","kind":"loop","params":{"max_iterations":1,"steps":[{"kind":"log"}]}},{"id":"outside","kind":"loop","params":{"max_iterations":1,"steps":[{"kind":"log"}]}}],"edges":[{"id":"a","source":"source","target":"finish"},{"id":"b","source":"finish","target":"loop"}]}`
		oldNodes = strings.Replace(nodes[:len(nodes)-1], `"thread":`, `"output":{"saved_prefix":true},"thread":`, 1) + `,{"node_id":"loop","status":"skipped"},{"node_id":"outside","status":"success","output":{"retained":true}}]`
	}

	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		for _, row := range []struct {
			query string
			args  []any
		}{
			{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			 ('owner','workflow-owner','disabled','Owner',0,?),('outsider','workflow-outsider','disabled','Outsider',0,?)`, []any{stamp, stamp}},
			{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('saved-workspace','Saved workspace',?,?)`, []any{root, stamp}},
			{`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('saved-workspace','owner','editor')`, nil},
			{`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES
			 ('owner','workflows','edit'),('owner','agents','view'),
			 ('outsider','workflows','view'),('outsider','agents','view')`, nil},
			{`INSERT INTO workflows(id,workspace_id,name,graph_json,version,created_by,created_at,updated_at)
			 VALUES('saved-workflow','saved-workspace','Current definition','{"nodes":[],"edges":[]}',2,'owner',?,?)`, []any{stamp, stamp}},
			{`INSERT INTO workflow_versions(id,workflow_id,version,name,graph_json,created_by,created_at)
			 VALUES('saved-version','saved-workflow',1,'Historical definition',?,'owner',?)`, []any{definition, stamp}},
			{`INSERT INTO workflow_runs(id,workflow_id,workspace_id,status,nodes_json,progress_json,created_by,started_at,finished_at,workflow_version,rev)
			 VALUES('saved-run','saved-workflow','saved-workspace','error',?,NULL,'owner',?,?,1,11)`, []any{oldNodes, stamp, stamp}},
			{`INSERT INTO agent_runtime_sessions(id,workspace_id,provider,title,cwd,closed,created_by,created_at,last_active_at,last_seq,seq_reserved,meta)
			 VALUES('saved-step-thread','saved-workspace','codex','Saved step',?,1,'owner',?,?,12,12,'{"source":"workflow"}')`, []any{root, stamp, stamp}},
			{`INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json) VALUES
			 ('saved-step-thread','turn','saved-turn',11,'{"id":"saved-turn","ordinal":3,"status":"completed","started_at":null,"completed_at":null}'),
			 ('saved-step-thread','turn_item','saved-item',12,'{"id":"saved-item","ordinal":3,"turn_id":"saved-turn","status":"completed","type":"user_message","text":"saved fixture conversation","updated_at":"2025-12-01T00:00:00Z"}')`, nil},
		} {
			if _, err := tx.Exec(row.query, row.args...); err != nil {
				return err
			}
		}
		return nil
	})

	store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if downstream {
		for _, id := range []string{"loop", "outside"} {
			checkpoint := workflows.WorkflowCheckpoint{
				NodeID: id + "#1.0", LoopID: id, Iteration: 1, Kind: "log",
				Status: workflows.NodeSuccess, Attempts: 1, Input: json.RawMessage(`null`),
				Output: json.RawMessage(`{"saved_checkpoint":true}`), UpdatedAt: chronotime.Now(),
			}
			if err := workflows.NewStore(store).SaveCheckpoint(ctx, "saved-run", checkpoint); err != nil {
				t.Fatal(err)
			}
		}
	}
	options := privateFixtureBootOptions(t)
	if activation != "" {
		options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+activation)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	options.apiOrigin = "http://" + listener.Addr().String()
	app, err := newApplication(ctx, store, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	f := &bootFixture{app: app, store: store, options: options}
	tokenFor := func(user string) string {
		t.Helper()
		token, err := auth.New(store).Issue(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	owner, outsider := tokenFor("owner"), tokenFor("outsider")
	const runPath = "/api/v1/workflow-runs/saved-run"
	const threadPath = "/api/v1/runtime-sessions/saved-step-thread/events?after_sequence=0&tail_turns=1&compact=true"
	checkThread := func(node map[string]any, wantDigest bool) {
		t.Helper()
		saved, _ := node["thread"].(map[string]any)
		if saved["thread_id"] != "saved-step-thread" || saved["runner"] != "threads" ||
			saved["provider"] != "codex" || saved["model"] != "fixture-model" || saved["start_ordinal"] != float64(3) {
			t.Fatalf("saved step lost its thread or cursor: %v", saved)
		}
		digest, hasDigest := saved["digest"]
		if hasDigest != wantDigest || (wantDigest && digest.(map[string]any)["last_answer_excerpt"] != "retained fixture digest") {
			t.Fatalf("wrong digest visibility: %v", saved)
		}
	}
	checkRun := func(doc map[string]any, wantDigest bool) {
		t.Helper()
		if doc["id"] != "saved-run" || doc["workflow_version"] != float64(1) {
			t.Fatalf("wrong run identity or pinned definition: %v", doc)
		}
		for _, entry := range doc["nodes"].([]any) {
			if node := entry.(map[string]any); node["node_id"] == "source" {
				checkThread(node, wantDigest)
				return
			}
		}
		t.Fatal("saved step absent")
	}
	full := mountedWorkflowDecode[map[string]any](t, call(t, app.handler, http.MethodGet, runPath, "", owner, nil))
	checkRun(full, true)
	checkProgress := func() {
		t.Helper()
		progress := mountedWorkflowDecode[map[string]any](t, call(t, app.handler, http.MethodGet, runPath+"/progress", "", owner, nil))
		checkRun(progress["run"].(map[string]any), false)
	}
	checkProgress()

	retry := `{"node_id":"finish"}`
	if downstream {
		retry = `{"node_id":"finish","include_downstream":true}`
	}
	sink := &savedPlannerTraceSink{enabled: true}
	parent := telemetry.NewSpanRecord("http.post.workflow-runs..id..retry-node", "workflows", 0)
	trace := func(r *http.Request) {
		*r = *r.WithContext(telemetry.Scope(r.Context(), sink, parent))
	}
	if downstream {
		status(t, call(t, app.handler, http.MethodPost, runPath+"/retry-node", retry, outsider, trace), http.StatusForbidden)
		for _, span := range sink.spans {
			if span.Name == workflowReplayPlanner {
				t.Fatal("a denied caller reached the installed planner")
			}
		}
	}
	status(t, call(t, app.handler, http.MethodPost, runPath+"/retry-node", retry, owner, trace), http.StatusOK)
	result := mountedWorkflowWait(t, f, "saved-run", func(run workflows.WorkflowRun) bool { return run.Status == workflows.RunSuccess })
	if downstream {
		checkSavedReplayCheckpoints(t, store, result.ID)
		wantSpans := 0
		if activation != "" {
			wantSpans = 1
		}
		var plannerSpans int
		for _, span := range sink.spans {
			if span.Name == workflowReplayPlanner {
				plannerSpans++
				if span.Status != "ok" || span.TraceID != parent.TraceID || len(span.Attributes) != 0 {
					t.Fatalf("wrong planner attribution: %v", span)
				}
			}
		}
		if plannerSpans != wantSpans {
			t.Fatalf("got %d accepted planner spans; want %d", plannerSpans, wantSpans)
		}
	}
	checkProgress()
	detail := mountedWorkflowDecode[map[string]any](t, call(t, app.handler, http.MethodGet, runPath+"/nodes/source", "", owner, nil))
	checkThread(detail["body"].(map[string]any), true)

	history := call(t, app.handler, http.MethodGet, threadPath, "", owner, nil)
	status(t, history, http.StatusOK)
	if !strings.Contains(history.Body.String(), "saved fixture conversation") {
		t.Fatal("shared Threads history omitted the persisted conversation")
	}
	status(t, call(t, app.handler, http.MethodGet, runPath+"/progress", "", outsider, nil), http.StatusForbidden)
	status(t, call(t, app.handler, http.MethodGet, threadPath, "", outsider, nil), http.StatusForbidden)

	var stored string
	if err := store.Reader.QueryRowContext(ctx, `SELECT json_extract(node.value,'$.thread')
		FROM workflow_runs r,json_each(r.nodes_json) node WHERE r.id='saved-run' AND json_extract(node.value,'$.node_id')='source'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := json.Unmarshal([]byte(stored), &saved); err != nil {
		t.Fatal(err)
	}
	checkThread(map[string]any{"thread": saved}, true)
	if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
		t.Fatal("workflow changed the preceding migration ledger")
	}
}

func checkSavedReplayCheckpoints(t *testing.T, store *state.Store, runID string) {
	t.Helper()
	ctx := context.Background()
	for _, id := range []string{"loop", "outside"} {
		checkpoint, err := workflows.NewStore(store).Checkpoint(ctx, runID, id+"#1.0")
		if err != nil || checkpoint == nil {
			t.Fatal(errors.Join(err, errors.New("loop checkpoint missing: "+id)))
		}
		retained := strings.Contains(string(checkpoint.Output), "saved_checkpoint")
		if retained != (id == "outside") || checkpoint.Status != workflows.NodeSuccess {
			t.Fatalf("wrong persisted checkpoint after replay: %v", checkpoint)
		}
	}
}
