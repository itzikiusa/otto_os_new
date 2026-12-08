package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/channels"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workflows"
)

type adoptedScheduleRejectSend struct{}

func (adoptedScheduleRejectSend) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("workflow schedule fixture forbids HTTP sends")
}

func (adoptedScheduleRejectSend) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return nil, errors.New("workflow schedule fixture forbids DNS")
}

// Start from the predecessor's committed cursor and pending run. No trigger
// supervisor is needed to recover that run on the selected adopted profile.
func TestAdoptedWorkflowScheduleRecoversPinnedOccurrenceOnce(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	path := filepath.Join(root, "otto.db")
	const (
		armed   = "2025-12-01T03:00:00Z"
		at      = "2025-12-01T03:15:00+00:00"
		old     = `{"nodes":[{"id":"old-step","kind":"log"}],"edges":[]}`
		edit    = `{"graph":{"nodes":[{"id":"edited-step","kind":"log"}],"edges":[]}}`
		spec    = `{"cadence":"once","run_at":"2025-12-01T09:00","timezone":"Asia/Kathmandu","prompt":"saved occurrence","last_run":"` + at + `"}`
		runPath = "/api/v1/workflows/scheduled-wf/runs"
		wfPath  = "/api/v1/workflows/scheduled-wf"
	)
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		for _, row := range []struct {
			query string
			args  []any
		}{
			{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			    ('editor','schedule-editor','fixture-disabled','Schedule editor',0,?),
			    ('viewer','schedule-viewer','fixture-disabled','Schedule viewer',0,?)`, []any{armed, armed}},
			{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('schedule-ws','Saved schedule',?,?)`, []any{root, armed}},
			{`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES
			    ('schedule-ws','editor','editor'),('schedule-ws','viewer','viewer')`, nil},
			{`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES
			    ('editor','workflows','edit'),('viewer','workflows','edit')`, nil},
			{`INSERT INTO workflows(id,workspace_id,name,graph_json,version,created_by,created_at,updated_at)
			    VALUES('scheduled-wf','schedule-ws','Schedule fixture',?,1,'editor',?,?)`, []any{old, armed, armed}},
			{`INSERT INTO workflow_versions(id,workflow_id,version,name,graph_json,created_by,created_at)
			    VALUES('scheduled-v1','scheduled-wf',1,'Schedule fixture',?,'editor',?)`, []any{old, armed}},
			{`INSERT INTO workflow_triggers(id,workflow_id,kind,spec_json,enabled,created_at,armed_at,admission_generation)
			    VALUES('scheduled-trigger','scheduled-wf','schedule',?,1,?,?,4)`, []any{spec, armed, armed}},
			{`INSERT INTO workflow_runs(id,workflow_id,workspace_id,status,input_json,nodes_json,started_at,workflow_version)
			    VALUES('scheduled-run','scheduled-wf','schedule-ws','pending','{"trigger":"schedule","prompt":"saved occurrence"}','[]',?,1)`, []any{at}},
		} {
			if _, err := tx.Exec(row.query, row.args...); err != nil {
				return err
			}
		}
		return nil
	})

	open := func(t *testing.T) (*application, *state.Store) {
		t.Helper()
		store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		})
		opts := privateFixtureBootOptions(t)
		opts.apiOrigin = "http://127.0.0.1:1"
		opts.DisableBuiltinGit = true
		opts.Secrets = secrets.NewFileStore(filepath.Join(root, "fixture-secrets"))
		client := &http.Client{Transport: adoptedScheduleRejectSend{}}
		opts.ChannelTransports = channels.NewTransports(channels.TransportOptions{
			HTTP: client, Upload: client, WebhookGuard: &netguard.Guard{
				Resolver: adoptedScheduleRejectSend{},
				Proxy: func(*http.Request) (*url.URL, error) {
					return nil, errors.New("workflow schedule fixture forbids proxies")
				},
				DialContext: func(context.Context, string, string) (net.Conn, error) {
					return nil, errors.New("workflow schedule fixture forbids sockets")
				},
			},
		})
		app, err := newApplication(ctx, store, opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Close)
		return app, store
	}
	var editorToken, viewerToken string
	read := func(t *testing.T, app *application, want workflows.RunStatus) workflows.WorkflowRun {
		t.Helper()
		runs := mountedWorkflowDecode[[]workflows.WorkflowRun](t, call(t, app.handler, "GET", runPath, "", viewerToken, nil))
		if len(runs) != 1 || runs[0].ID != "scheduled-run" || runs[0].Status != want ||
			runs[0].WorkflowVersion == nil || *runs[0].WorkflowVersion != 1 || runs[0].CreatedBy != nil ||
			runs[0].ResumeAttempts != 0 || !strings.Contains(string(runs[0].Input), "saved occurrence") {
			t.Fatalf("expected the one pinned schedule occurrence, got %+v", runs)
		}
		return runs[0]
	}
	checkTrigger := func(t *testing.T, app *application) {
		t.Helper()
		triggers := mountedWorkflowDecode[[]workflows.WorkflowTrigger](t, call(t, app.handler, "GET", wfPath+"/triggers", "", viewerToken, nil))
		if len(triggers) != 1 {
			t.Fatalf("expected one preserved trigger, got %d", len(triggers))
		}
		var fields struct {
			LastRun  string `json:"last_run"`
			Timezone string `json:"timezone"`
		}
		tr := triggers[0]
		if err := json.Unmarshal(tr.Spec, &fields); err != nil || fields.LastRun != at ||
			fields.Timezone != "Asia/Kathmandu" || tr.ID != "scheduled-trigger" || !tr.Enabled {
			t.Fatalf("saved trigger or occurrence cursor changed: %+v %v", tr, err)
		}
	}
	assertDispatches := func(t *testing.T, db *state.Store, want string) {
		t.Helper()
		var got string
		err := db.Reader.QueryRowContext(ctx, `SELECT COALESCE(group_concat(status||':'||version,';'),'')
			FROM (SELECT status,version FROM fixture_workflow_dispatch ORDER BY seq)`).Scan(&got)
		if err != nil || got != want {
			t.Fatalf("owned execution transitions = %q, want %q (%v)", got, want, err)
		}
	}

	if !t.Run("adopt and edit while pending", func(t *testing.T) {
		app, store := open(t)
		var err error
		editorToken, err = auth.New(store).Issue(ctx, "editor")
		if err != nil {
			t.Fatal(err)
		}
		viewerToken, err = auth.New(store).Issue(ctx, "viewer")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Writer.ExecContext(ctx, `CREATE TABLE fixture_workflow_dispatch(
			seq INTEGER PRIMARY KEY,status TEXT NOT NULL,version INTEGER NOT NULL);
			CREATE TRIGGER fixture_track_workflow_dispatch AFTER UPDATE OF status ON workflow_runs
			WHEN NEW.workflow_id='scheduled-wf' AND OLD.status<>NEW.status AND NEW.status IN ('running','success')
			BEGIN INSERT INTO fixture_workflow_dispatch(status,version) VALUES(NEW.status,NEW.workflow_version); END;`); err != nil {
			t.Fatal(err)
		}
		read(t, app, workflows.RunPending)
		checkTrigger(t, app)
		status(t, call(t, app.handler, "PATCH", wfPath, edit, viewerToken, nil), 403)
		wf := mountedWorkflowDecode[workflows.Workflow](t, call(t, app.handler, "PATCH", wfPath, edit, editorToken, nil))
		if wf.Version != 2 || len(wf.Graph.Nodes) != 1 || wf.Graph.Nodes[0].ID != "edited-step" {
			t.Fatal("ordinary edit did not save a distinct revision")
		}
		read(t, app, workflows.RunPending)
		assertDispatches(t, store, "")
	}) {
		return
	}

	var settledRev int64
	if !t.Run("cold recovery executes the pinned definition", func(t *testing.T) {
		app, store := open(t)
		read(t, app, workflows.RunPending)
		sub := app.eventBus.Subscribe()
		defer sub.Close()
		if err := app.recoverBeforeBackground(ctx); err != nil {
			t.Fatal(err)
		}
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		for {
			event, err := sub.Recv(wait)
			if err != nil {
				t.Fatalf("waiting for original scheduled run: %v", err)
			}
			if update, ok := event.(events.WorkflowRunUpdated); ok && update.RunID == "scheduled-run" {
				if update.Status == "error" || update.Status == "canceled" {
					t.Fatalf("recovered occurrence settled as %s", update.Status)
				}
				if update.Status == "success" {
					break
				}
			}
		}
		row := read(t, app, workflows.RunSuccess)
		if len(row.Nodes) != 1 || row.Nodes[0].NodeID != "old-step" || row.Nodes[0].Status != workflows.NodeSuccess {
			t.Fatal("cold recovery executed the edited definition", row.Nodes)
		}
		checkTrigger(t, app)
		assertDispatches(t, store, "running:1;success:1")
		settledRev = row.Rev
	}) {
		return
	}

	t.Run("cold reopen and same occurrence do not dispatch", func(t *testing.T) {
		app, store := open(t)
		if err := app.recoverBeforeBackground(ctx); err != nil {
			t.Fatal(err)
		}
		scheduler, err := workflows.NewTriggerRuntime(ctx, app.workflows.service, workflows.TriggerRuntimeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		now, err := chronotime.ParseRFC3339(at)
		if err != nil {
			t.Fatal(err)
		}
		err = scheduler.TickSchedules(ctx, now)
		scheduler.Close()
		if err != nil {
			t.Fatal(err)
		}
		if row := read(t, app, workflows.RunSuccess); row.Rev != settledRev {
			t.Fatal("cold reopen rewrote the original completed run")
		}
		checkTrigger(t, app)
		app.Close()
		assertDispatches(t, store, "running:1;success:1")
		if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
			t.Fatal("recovery altered the signed release ledger")
		}
	})
}
