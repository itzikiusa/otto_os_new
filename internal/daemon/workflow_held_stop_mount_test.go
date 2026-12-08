package daemon

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/state"
	"otto/internal/usage/budget"
	"otto/internal/workflowhttp"
	"otto/internal/workflows"
	"otto/internal/workspaces"
)

type adoptedStopBudget struct{}

func (adoptedStopBudget) CheckBudget(context.Context, string, string) budget.Verdict {
	return budget.Verdict{Blocked: true}
}

// The preceding release's Pause writes a settled canceled row carrying a
// paused hold. The installed Inbox exposes Stop from its saved overview.
func TestMountedAdoptedWorkflowStopClearsSavedHoldAcrossReopen(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	path := filepath.Join(root, "otto.db")
	const (
		stamp     = "2025-12-01T09:00:00Z"
		runPath   = "/api/v1/workflow-runs/saved-run"
		plainPath = "/api/v1/workflow-runs/finished-run"
		inboxPath = "/api/v1/workspaces/saved-ws/workflow-runs?limit=30"
		graph     = `{"nodes":[{"id":"first","kind":"log"},{"id":"barrier","kind":"delay"}],"edges":[{"id":"a","source":"first","target":"barrier"}]}`
		nodes     = `[{"node_id":"first","status":"success","output":{"retained":true}},{"node_id":"barrier","status":"pending"}]`
		hold      = `{"kind":"paused","reason":"Paused by Workflow editor","since":"` + stamp + `","by":"editor","node_ids":["barrier"]}`
		overview  = `{"rev":11,"state":"paused","headline":"Paused by Workflow editor","hold":` + hold + `,"attention":[],"deliverables":[]}`
	)
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		for _, row := range []struct {
			query string
			args  []any
		}{
			{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			    ('editor','workflow-editor','disabled','Workflow editor',0,?),
			    ('viewer','workflow-viewer','disabled','Workflow viewer',0,?),
			    ('outsider','workflow-outsider','disabled','Unrelated person',0,?)`, []any{stamp, stamp, stamp}},
			{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('saved-ws','Saved workspace',?,?)`, []any{root, stamp}},
			{`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES
			    ('saved-ws','editor','editor'),('saved-ws','viewer','viewer')`, nil},
			{`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES
			    ('editor','workflows','edit'),('viewer','workflows','edit'),('outsider','workflows','edit')`, nil},
			{`INSERT INTO workflows(id,workspace_id,name,version,created_by,created_at,updated_at)
			    VALUES('saved-wf','saved-ws','Current workflow',2,'editor',?,?)`, []any{stamp, stamp}},
			{`INSERT INTO workflow_versions(id,workflow_id,version,name,graph_json,created_by,created_at)
			    VALUES('saved-v1','saved-wf',1,'Paused workflow definition',?,'editor',?)`, []any{graph, stamp}},
			{`INSERT INTO workflow_runs(id,workflow_id,workspace_id,status,input_json,nodes_json,error,
			    created_by,started_at,finished_at,workflow_version,rev,hold_json,overview_json)
			    VALUES('saved-run','saved-wf','saved-ws','canceled','{"fixture":"retained"}',?,'paused',
			    'editor',?,?,1,11,?,?)`, []any{nodes, stamp, stamp, hold, overview}},
			{`INSERT INTO workflow_runs(id,workflow_id,workspace_id,status,created_by,started_at,
			    finished_at,workflow_version,rev,overview_json)
			    VALUES('finished-run','saved-wf','saved-ws','success','editor','2025-12-01T08:00:00Z',
			    ?,1,21,'{"rev":21,"state":"succeeded","headline":"Original result","attention":[],"deliverables":[]}')`, []any{stamp}},
		} {
			if _, err := tx.Exec(row.query, row.args...); err != nil {
				return err
			}
		}
		return nil
	})

	var dispatches atomic.Int32
	open := func(t *testing.T) (*state.Store, http.Handler, *events.Bus) {
		t.Helper()
		db, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		bus, err := events.NewBus(32)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(bus.Close)
		life, cancel := context.WithCancel(ctx)
		t.Cleanup(cancel)
		store, triggers, progress := workflows.NewStore(db), workflows.NewTriggersStore(db), workflows.NewProgressStore(db)
		ws := workspaces.New(db)
		service, err := workflows.NewService(workflows.ServiceOptions{
			Store: store, Triggers: triggers, Progress: progress, Workspaces: ws,
			Budget: adoptedStopBudget{}, Events: bus, DataDir: root, Lifecycle: life,
			GraphOrder: func(context.Context, workflows.Graph) ([]string, bool) {
				dispatches.Add(1)
				return nil, false
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(service.Close)
		tokens := auth.New(db)
		handler, err := workflowhttp.New(workflowhttp.Options{
			Store: store, Triggers: triggers, Progress: progress, Workspaces: ws, Service: service,
			RepoLocator: workflowhttp.NewNeutralRepoLocator(), Policy: workflowhttp.NewPolicy(db), Events: bus, DataDir: root,
			Resolve: func(r *http.Request) (auth.Context, error) {
				bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
				if !ok {
					return auth.Context{}, core.Error{Kind: core.Unauthorized}
				}
				return tokens.Authenticate(r.Context(), bearer)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(handler.Close)
		channel, err := workflowhttp.NewChannelTrigger(life, handler)
		if err != nil {
			t.Fatal(err)
		}
		mount := &workflowRuntime{ctx: life, cancel: cancel, done: make(chan struct{}), handler: handler, service: service, channelTrigger: channel}
		t.Cleanup(mount.Close)
		return db, dispatchWorkflows(http.NotFoundHandler(), mount), bus
	}
	readStored := func(t *testing.T, db *state.Store) (int64, *string, *string, string) {
		t.Helper()
		var rev int64
		var hold, overview *string
		var retained string
		err := db.Reader.QueryRowContext(ctx, `SELECT rev,hold_json,overview_json,
			json_array(id,workflow_id,workspace_id,status,workflow_version,input_json,nodes_json,
			    progress_json,error,created_by,started_at,finished_at)
			FROM workflow_runs WHERE id='saved-run'`).Scan(&rev, &hold, &overview, &retained)
		if err != nil {
			t.Fatal(err)
		}
		return rev, hold, overview, retained
	}
	var editorToken, viewerToken, retained string
	if !t.Run("stop previously paused run", func(t *testing.T) {
		db, handler, bus := open(t)
		issue := func(user string) string {
			t.Helper()
			token, err := auth.New(db).Issue(ctx, user)
			if err != nil {
				t.Fatal(err)
			}
			return token
		}
		editorToken, viewerToken = issue("editor"), issue("viewer")
		outsiderToken := issue("outsider")
		page := mountedWorkflowDecode[workflows.RunHistoryPage](t, call(t, handler, "GET", inboxPath, "", viewerToken, nil))
		if len(page.Items) != 2 || page.Items[0].ID != "saved-run" || page.Items[0].Overview == nil ||
			page.Items[0].Overview.State != "paused" || page.Items[0].Overview.Hold == nil {
			t.Fatalf("preceding pause missing from ordinary Inbox: %+v", page.Items)
		}
		rev, storedHold, storedOverview, original := readStored(t, db)
		if rev != 11 || storedHold == nil || *storedHold != hold || storedOverview == nil || *storedOverview != overview {
			t.Fatal("fixture no longer represents a preceding paused run")
		}
		retained = original
		for _, reject := range []struct {
			token  string
			status int
		}{{"", 401}, {viewerToken, 403}, {outsiderToken, 403}} {
			status(t, call(t, handler, "POST", runPath+"/cancel", `{}`, reject.token, nil), reject.status)
		}
		rev, storedHold, storedOverview, got := readStored(t, db)
		if rev != 11 || storedHold == nil || *storedHold != hold || storedOverview == nil || *storedOverview != overview || got != retained {
			t.Fatal("denied Stop changed the preceding run")
		}
		sub := bus.Subscribe()
		defer sub.Close()
		plain := mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, handler, "POST", plainPath+"/cancel", `{}`, editorToken, nil))
		if plain.ID != "finished-run" || plain.Status != workflows.RunSuccess || plain.Rev != 21 {
			t.Fatalf("Stop changed a successful run without a hold: id=%s status=%s rev=%d", plain.ID, plain.Status, plain.Rev)
		}
		for range 2 {
			row := mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, handler, "POST", runPath+"/cancel", `{}`, editorToken, nil))
			if row.ID != "saved-run" || row.Status != workflows.RunCanceled || row.Rev != 12 ||
				row.WorkflowVersion == nil || *row.WorkflowVersion != 1 {
				t.Fatalf("Stop retained the settled hold instead of committing one revision: id=%s status=%s rev=%d", row.ID, row.Status, row.Rev)
			}
		}
		updates := 0
		for {
			event, err := sub.TryRecv()
			if err != nil {
				break
			}
			if update, ok := event.(events.WorkflowRunUpdated); ok {
				if update.RunID != "saved-run" || update.Status != "canceled" || update.Rev != 12 {
					t.Fatalf("unexpected Stop update: %+v", update)
				}
				updates++
			}
		}
		if updates != 1 {
			t.Fatalf("Stop published %d updates for the committed revision, want 1", updates)
		}
	}) {
		return
	}
	t.Run("reopen canceled run", func(t *testing.T) {
		db, handler, _ := open(t)
		page := mountedWorkflowDecode[workflows.RunHistoryPage](t, call(t, handler, "GET", inboxPath, "", viewerToken, nil))
		if len(page.Items) != 2 || page.Items[0].ID != "saved-run" ||
			page.Items[0].Status != workflows.RunCanceled || page.Items[0].Overview != nil {
			t.Fatalf("reopened Inbox still presents the removed hold: %+v", page.Items)
		}
		plain := page.Items[1]
		if plain.ID != "finished-run" || plain.Status != workflows.RunSuccess ||
			plain.Overview == nil || plain.Overview.Headline != "Original result" {
			t.Fatalf("Stop changed the successful run's saved overview: %+v", plain)
		}
		rev, storedHold, storedOverview, got := readStored(t, db)
		if rev != 12 || storedHold != nil || storedOverview != nil || got != retained || dispatches.Load() != 0 {
			t.Fatal("Stop changed retained run data or executed a workflow")
		}
		if got := mcpReleaseLedgerWitness(t, db.Reader); got != ledger {
			t.Fatal("Stop altered the signed predecessor migration ledger")
		}
	})
}
