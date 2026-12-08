package daemon

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"otto/internal/auth"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workflows"
	"path/filepath"
	"strings"
	"testing"
)

func TestMountedAdoptedWorkflowEditRetryChecksSavedVersion(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	path := filepath.Join(root, "otto.db")
	const (
		id         = "01M950T2FE3VEESA7WM1Z9PMFD"
		restored   = "restored definition"
		edited     = "edited definition"
		at         = "2025-12-01T03:00:00Z"
		graph      = `{"nodes":[{"id":"inert","kind":"log"}],"edges":[]}`
		spec       = `{"cadence":"cron","expr":"0 12 * * 1","timezone":"Asia/Jerusalem"}`
		wfPath     = "/api/v1/workflows/" + id
		triggerID  = "disabled-schedule"
		edit       = `{"instructions":"` + edited + `","expected_version":3}`
		faultCause = "fixture rejected workflow snapshot"
	)
	// Only the already-restored workflow identity, version and disabled cron
	// specification come from the signed replay. All data is a new fixture.
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		for _, row := range []struct {
			query string
			args  []any
		}{
			{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)
				VALUES('editor','retry-editor','fixture-disabled','Retry editor',0,?)`, []any{at}},
			{`INSERT INTO workspaces(id,name,root_path,created_at)
				VALUES('saved-ws','Saved workflow fixture',?,?)`, []any{root, at}},
			{`INSERT INTO workspace_members(workspace_id,user_id,role)
				VALUES('saved-ws','editor','editor')`, nil},
			{`INSERT INTO user_feature_grants(user_id,feature,capability)
				VALUES('editor','workflows','edit')`, nil},
			{`INSERT INTO workflows(id,workspace_id,name,instructions,graph_json,version,created_by,created_at,updated_at)
				VALUES(?,'saved-ws','Old version and triggers',?,?,3,'editor',?,?)`, []any{id, restored, graph, at, at}},
			{`INSERT INTO workflow_versions(id,workflow_id,version,name,instructions,graph_json,created_by,created_at,note)
				VALUES('synthetic-v1',?,1,'Old version and triggers',?,?,'editor',?,'initial'),
				('synthetic-v2',?,2,'Old version and triggers','earlier edit',?,'editor',?,'edited'),
				('synthetic-v3',?,3,'Old version and triggers',?,?,'editor',?,'restored from v1')`, []any{id, restored, graph, at, id, graph, at, id, restored, graph, at}},
			{`INSERT INTO workflow_triggers(id,workflow_id,kind,spec_json,enabled,created_at)
				VALUES(?,?,'schedule',?,0,?)`, []any{triggerID, id, spec, at}},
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
		app, err := newApplication(ctx, store, opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(app.Close)
		return app, store
	}

	var token string
	assertSaved := func(t *testing.T, app *application, version int64, instructions string) {
		t.Helper()
		wf := mountedWorkflowDecode[workflows.Workflow](t, call(t, app.handler, "GET", wfPath, "", token, nil))
		if wf.ID != id || wf.Version != version || wf.Instructions != instructions ||
			len(wf.Graph.Nodes) != 1 || wf.Graph.Nodes[0].ID != "inert" {
			t.Fatalf("saved definition = %+v, want version %d and instructions %q", wf, version, instructions)
		}
		history := mountedWorkflowDecode[[]workflows.WorkflowVersionSummary](t, call(t, app.handler, "GET", wfPath+"/versions?summary=true", "", token, nil))
		if len(history) != int(version) || history[0].Version != version ||
			history[version-3].Version != 3 || history[version-3].ID != "synthetic-v3" {
			t.Fatalf("unexpected saved history: %+v", history)
		}
		historical := mountedWorkflowDecode[workflows.WorkflowVersion](t, call(t, app.handler, "GET", wfPath+fmt.Sprintf("/versions/%d", version), "", token, nil))
		if historical.WorkflowID != id || historical.Version != version || historical.Instructions != instructions {
			t.Fatalf("snapshot and live definition disagree: %+v", historical)
		}
		triggers := mountedWorkflowDecode[[]workflows.WorkflowTrigger](t, call(t, app.handler, "GET", wfPath+"/triggers", "", token, nil))
		if len(triggers) != 1 || triggers[0].ID != triggerID || triggers[0].WorkflowID != id ||
			triggers[0].Kind != "schedule" || triggers[0].Enabled || triggers[0].ArmedAt != nil {
			t.Fatalf("disabled trigger changed: %+v", triggers)
		}
		var schedule struct {
			Cadence  string `json:"cadence"`
			Expr     string `json:"expr"`
			Timezone string `json:"timezone"`
		}
		if err := json.Unmarshal(triggers[0].Spec, &schedule); err != nil ||
			schedule.Cadence != "cron" || schedule.Expr != "0 12 * * 1" || schedule.Timezone != "Asia/Jerusalem" {
			t.Fatalf("saved trigger specification changed: %s (%v)", triggers[0].Spec, err)
		}
	}

	if !t.Run("snapshot fault then one committed retry", func(t *testing.T) {
		app, store := open(t)
		var err error
		token, err = auth.New(store).Issue(ctx, "editor")
		if err != nil {
			t.Fatal(err)
		}
		assertSaved(t, app, 3, restored)
		if _, err := store.Writer.ExecContext(ctx, `CREATE TRIGGER fixture_reject_workflow_edit
			BEFORE INSERT ON workflow_versions WHEN NEW.workflow_id='`+id+`' AND NEW.version=4
			BEGIN SELECT RAISE(FAIL, '`+faultCause+`'); END`); err != nil {
			t.Fatal(err)
		}
		failed := call(t, app.handler, "PATCH", wfPath, edit, token, nil)
		status(t, failed, http.StatusInternalServerError)
		if !strings.Contains(failed.Body.String(), faultCause) {
			t.Fatalf("snapshot fault was not reached: %s", failed.Body.String())
		}
		assertSaved(t, app, 3, restored)
		if _, err := store.Writer.ExecContext(ctx, "DROP TRIGGER fixture_reject_workflow_edit"); err != nil {
			t.Fatal(err)
		}
		got := mountedWorkflowDecode[workflows.Workflow](t, call(t, app.handler, "PATCH", wfPath, edit, token, nil))
		if got.ID != id || got.Version != 4 || got.Instructions != edited {
			t.Fatalf("retry did not commit one edit: %+v", got)
		}
	}) {
		return
	}

	t.Run("reopen then reject stale replay", func(t *testing.T) {
		app, store := open(t)
		assertSaved(t, app, 4, edited)
		replay := call(t, app.handler, "PATCH", wfPath, edit, token, nil)
		if replay.Code != http.StatusConflict {
			t.Errorf("stale replay HTTP %d want 409: %s", replay.Code, replay.Body.String())
		} else if body := jsonBody(t, replay); body["code"] != "conflict" ||
			body["message"] != "conflict: workflow changed elsewhere (now version 4)" {
			t.Errorf("unexpected stale version problem: %+v", body)
		}
		assertSaved(t, app, 4, edited)
		if got := mcpReleaseLedgerWitness(t, store.Reader); got != ledger {
			t.Fatal("workflow edit changed the signed release ledger")
		}
	})
}
