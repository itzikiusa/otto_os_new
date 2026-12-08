package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"otto/internal/state"
	"strings"
	"sync"
	"testing"
)

func workflowDB(t *testing.T) (*Store, *state.Store) {
	t.Helper()
	db, e := featureTemplate.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	e = db.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec(`INSERT INTO users(id,username,password_hash,created_at) VALUES('u','fixture','none','2026-01-01T00:00:00Z'); INSERT INTO workspaces(id,name,root_path,created_at) VALUES('w','fixture','/fixture','2026-01-01T00:00:00Z')`)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	return NewStore(db), db
}
func TestStoreAtomicVersionPublicationAndAdmission(t *testing.T) {
	t.Parallel()
	s, _ := workflowDB(t)
	ctx := context.Background()
	wf, e := s.Create(ctx, "w", "A", "d", "rules", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	if wf.Version != 1 || wf.OnRestart != "resume" {
		t.Fatal(wf)
	}
	name := "renamed"
	wf, e = s.Publish(ctx, wf.ID, PublishPatch{Name: &name, Note: "labels"})
	if e != nil || wf.Version != 1 {
		t.Fatal(wf, e)
	}
	instructions := "new rules"
	wf, e = s.Publish(ctx, wf.ID, PublishPatch{Instructions: &instructions, Note: "changed"})
	if e != nil || wf.Version != 2 {
		t.Fatal(wf, e)
	}
	versions, e := s.ListVersions(ctx, wf.ID)
	if e != nil || len(versions) != 2 || versions[0].Version != 2 || versions[0].Instructions != instructions {
		t.Fatal(versions, e)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	admitted := []WorkflowRun{}
	for range 8 {
		wg.Go(func() {
			r, e := s.AdmitRunIfIdle(ctx, wf.ID, "w", json.RawMessage(`{"x":1}`), strPtr("u"))
			if e != nil {
				t.Error(e)
			}
			if r != nil {
				mu.Lock()
				admitted = append(admitted, *r)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(admitted) != 1 || admitted[0].WorkflowVersion == nil || *admitted[0].WorkflowVersion != 2 {
		t.Fatal(admitted)
	}
	r := admitted[0]
	rev, e := s.RequestCancel(ctx, r.ID)
	if e != nil || rev == nil {
		t.Fatal(rev, e)
	}
	changed, e := s.UpdateRunIf(ctx, r.ID, []RunStatus{RunPending}, RunRunning, nil, nil, false)
	if e != nil || changed != nil {
		t.Fatal("late start resurrected", changed, e)
	}
	if _, e = s.UpdateRunProgress(ctx, r.ID, []NodeRunState{{NodeID: "n", Status: NodeSuccess, Output: json.RawMessage(`1`)}}); e != nil {
		t.Fatal(e)
	}
	got, e := s.GetRun(ctx, r.ID)
	if e != nil || got.Status != RunCanceled || len(got.Nodes) != 1 {
		t.Fatal(got, e)
	}
}
func TestStoreRetryCheckpointRollbackAndScope(t *testing.T) {
	t.Parallel()
	s, db := workflowDB(t)
	ctx := context.Background()
	wf, e := s.Create(ctx, "w", "A", "", "", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.CreateRun(ctx, wf.ID, "w", json.RawMessage(`null`), nil)
	if e != nil {
		t.Fatal(e)
	}
	cp := WorkflowCheckpoint{NodeID: "loop#0#0", LoopID: "loop", Status: NodeError, Input: json.RawMessage(`null`), Output: json.RawMessage(`null`), Error: strPtr("bad"), Attempts: 2}
	if e = s.SaveCheckpoint(ctx, r.ID, cp); e != nil {
		t.Fatal(e)
	}
	if _, e = s.UpdateRun(ctx, r.ID, RunError, nil, strPtr("failed"), true); e != nil {
		t.Fatal(e)
	}
	scope := RunScope{StartNode: strPtr("loop")}
	if e = s.PrepareRetry(ctx, r.ID, []string{"loop"}, false, scope); e != nil {
		t.Fatal(e)
	}
	got, e := s.Checkpoint(ctx, r.ID, cp.NodeID)
	if e != nil || got == nil || got.Status != NodePending || got.Attempts != 0 || got.Error != nil {
		t.Fatal(got, e)
	}
	if e = s.PrepareRetry(ctx, r.ID, []string{"loop"}, true, scope); e == nil {
		t.Fatal("active retry accepted")
	}
	got, e = s.Checkpoint(ctx, r.ID, cp.NodeID)
	if e != nil || got == nil {
		t.Fatal("losing retry removed checkpoint", e)
	}
	var raw string
	if e = db.Reader.QueryRow("SELECT resume_scope_json FROM workflow_runs WHERE id=?", r.ID).Scan(&raw); e != nil || !json.Valid([]byte(raw)) {
		t.Fatal(raw, e)
	}
}
func TestStoreApprovalGuardsActualPreviewAndCancel(t *testing.T) {
	t.Parallel()
	s, db := workflowDB(t)
	ctx := context.Background()
	wf, e := s.Create(ctx, "w", "A", "", "", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.CreateRun(ctx, wf.ID, "w", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	node := NodeRunState{NodeID: "gate", Status: NodeRunning, Output: json.RawMessage(`{"publication_preview":{"x":1}}`)}
	if _, e = s.UpdateRun(ctx, r.ID, RunRunning, []NodeRunState{node}, nil, false); e != nil {
		t.Fatal(e)
	}
	if e = db.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE workflow_runs SET waiting_approval=1,approval_node_id='gate' WHERE id=?", r.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.RecordApproval(ctx, r.ID, "gate", strPtr("u"), "approve", nil); e == nil {
		t.Fatal("unreviewed publication accepted")
	}
	raw, _ := wire(node)
	version, _ := detailVersion([]byte(raw))
	if _, e = s.RecordApproval(ctx, r.ID, "gate", strPtr("u"), "approve", &version); e != nil {
		t.Fatal(e)
	}
	if _, e = s.RecordApproval(ctx, r.ID, "gate", strPtr("u"), "again", &version); e == nil {
		t.Fatal("settled gate accepted again")
	}
}
func TestTriggerClaimsRetimeAndServerCursor(t *testing.T) {
	t.Parallel()
	s, db := workflowDB(t)
	ctx := context.Background()
	wf, e := s.Create(ctx, "w", "A", "", "", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	ts := NewTriggersStore(db)
	tr, e := ts.Create(ctx, NewWorkflowTrigger{WorkflowID: wf.ID, Kind: "schedule", Spec: json.RawMessage(`{"cadence":"once","run_at":"2026-01-01T00:00:00Z"}`), Enabled: true}, strPtr("u"))
	if e != nil {
		t.Fatal(e)
	}
	r, e := ts.ClaimScheduledRun(ctx, tr, "w", json.RawMessage(`{"trigger":"schedule"}`), "2026-01-01T00:01:00Z")
	if e != nil || r == nil {
		t.Fatal(r, e)
	}
	if dup, e := ts.ClaimScheduledRun(ctx, tr, "w", nil, "2026-01-01T00:01:00Z"); e != nil || dup != nil {
		t.Fatal(dup, e)
	}
	if _, e = s.RequestCancel(ctx, r.ID); e != nil {
		t.Fatal(e)
	}
	spec := json.RawMessage(`{"cadence":"once","run_at":"2026-01-01T00:00:00Z","last_run":"client","prompt":"edit"}`)
	edited, e := ts.Update(ctx, tr.ID, &spec, nil, strPtr("u"))
	if e != nil {
		t.Fatal(e)
	}
	var m map[string]any
	_ = json.Unmarshal(edited.Spec, &m)
	if m["last_run"] != "2026-01-01T00:01:00Z" || edited.AdmissionGeneration != tr.AdmissionGeneration+1 {
		t.Fatal(m, edited)
	}
	spec = json.RawMessage(`{"cadence":"once","run_at":"2026-02-01T00:00:00Z","last_run":"client"}`)
	retimed, e := ts.Update(ctx, tr.ID, &spec, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	_ = json.Unmarshal(retimed.Spec, &m)
	if _, exists := bindingFields(retimed.Spec)["last_run"]; exists || retimed.AdmissionGeneration != edited.AdmissionGeneration+1 {
		t.Fatal(retimed)
	}
	if stale, e := ts.ClaimScheduledRun(ctx, edited, "w", nil, "2026-01-01T00:02:00Z"); e != nil || stale != nil {
		t.Fatal(stale, e)
	}
}
func TestProgressProjectsRepairsWithoutTouchingRecoveryBody(t *testing.T) {
	t.Parallel()
	s, db := workflowDB(t)
	ctx := context.Background()
	wf, e := s.Create(ctx, "w", "A", "", "", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.CreateRun(ctx, wf.ID, "w", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	node := NodeRunState{NodeID: "n", Status: NodeSuccess, Output: json.RawMessage(`{"secret":"large"}`), Logs: []string{"one", "two"}}
	if _, e = s.UpdateRun(ctx, r.ID, RunSuccess, []NodeRunState{node}, nil, true); e != nil {
		t.Fatal(e)
	}
	ps := NewProgressStore(db)
	p, e := ps.Progress(ctx, r.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	if !json.Valid(p) || !strings.Contains(string(p), `"log_count":2`) || strings.Contains(string(p), "large") {
		t.Fatal(string(p))
	}
	var before string
	_ = db.Reader.QueryRow("SELECT nodes_json FROM workflow_runs WHERE id=?", r.ID).Scan(&before)
	if e = db.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE workflow_runs SET progress_json=NULL WHERE id=?", r.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if _, e = ps.Progress(ctx, r.ID, nil); e != nil {
		t.Fatal(e)
	}
	var after string
	_ = db.Reader.QueryRow("SELECT nodes_json FROM workflow_runs WHERE id=?", r.ID).Scan(&after)
	if before != after {
		t.Fatal("repair rewrote recovery JSON")
	}
}
func TestStoreRecoveryQueueDefinitionAndDelete(t *testing.T) {
	t.Parallel()
	s, _ := workflowDB(t)
	ctx := context.Background()
	wf, e := s.Create(ctx, "w", "A", "", "original", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.CreateRun(ctx, wf.ID, "w", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Delete(ctx, wf.ID); e == nil {
		t.Fatal("deleted live workflow")
	}
	ids, e := s.QueuedRunIDs(ctx)
	if e != nil || len(ids) != 1 || ids[0] != r.ID {
		t.Fatal(ids, e)
	}
	fresh := "changed"
	if _, e = s.Publish(ctx, wf.ID, PublishPatch{Instructions: &fresh, Note: "edit"}); e != nil {
		t.Fatal(e)
	}
	definition, e := s.DefinitionForRun(ctx, r)
	if e != nil || definition.Instructions != "original" {
		t.Fatal(definition, e)
	}
	states := []NodeRunState{{NodeID: "n", Status: NodeRunning, Output: json.RawMessage(`null`)}}
	if _, e = s.UpdateRun(ctx, r.ID, RunRunning, states, nil, false); e != nil {
		t.Fatal(e)
	}
	interrupted, e := s.InterruptedRuns(ctx)
	if e != nil || len(interrupted) != 1 {
		t.Fatal(interrupted, e)
	}
	scope, _ := wire(RunScope{StartNode: strPtr("n")})
	if _, e = s.PrepareResume(ctx, r.ID, states, scope, true); e != nil {
		t.Fatal(e)
	}
	got, e := s.GetRun(ctx, r.ID)
	if e != nil || got.ResumeAttempts != 1 || got.Status != RunPending {
		t.Fatal(got, e)
	}
	if _, e = s.RequestCancel(ctx, r.ID); e != nil {
		t.Fatal(e)
	}
	if e = s.Delete(ctx, wf.ID); e != nil {
		t.Fatal(e)
	}
	if !s.IsCanceled(ctx, r.ID) {
		t.Fatal("missing row doesn't stop driver")
	}
}
func TestProgressCheckpointGenerationAndProjectionClips(t *testing.T) {
	t.Parallel()
	s, db := workflowDB(t)
	ctx := context.Background()
	wf, e := s.Create(ctx, "w", "A", "", "", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.CreateRun(ctx, wf.ID, "w", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"a", "b", "c"} {
		if e = s.SaveCheckpoint(ctx, r.ID, WorkflowCheckpoint{NodeID: id, Status: NodeSuccess, Input: json.RawMessage(`null`), Output: json.RawMessage(`1`)}); e != nil {
			t.Fatal(e)
		}
	}
	ps := NewProgressStore(db)
	page, e := ps.CheckpointPage(ctx, r.ID, nil, 0, 2)
	if e != nil {
		t.Fatal(e)
	}
	var p struct {
		Generation int64             `json:"generation"`
		Next       *int64            `json:"next_after"`
		Items      []json.RawMessage `json:"items"`
	}
	if e = json.Unmarshal(page, &p); e != nil || p.Next == nil || len(p.Items) != 2 {
		t.Fatal(string(page), e)
	}
	if _, e = s.UpdateRun(ctx, r.ID, RunError, nil, nil, true); e != nil {
		t.Fatal(e)
	}
	if e = s.PrepareRetry(ctx, r.ID, []string{"a"}, true, RunScope{}); e != nil {
		t.Fatal(e)
	}
	if _, e = ps.CheckpointPage(ctx, r.ID, &p.Generation, *p.Next, 2); e == nil {
		t.Fatal("stale checkpoint generation accepted")
	}
	summary, e := NodeSummary(NodeRunState{NodeID: "n", Status: NodeError, Output: json.RawMessage(`null`), Error: strPtr(strings.Repeat("界", 1100))})
	if e != nil {
		t.Fatal(e)
	}
	var small struct {
		Error     string `json:"error"`
		HasOutput bool   `json:"has_output"`
	}
	if e = json.Unmarshal(summary, &small); e != nil || len([]rune(small.Error)) != 1024 || small.HasOutput {
		t.Fatal(small, e)
	}
}
func TestProjectionMemoBoundedAndInputChangesMiss(t *testing.T) {
	t.Parallel()
	s, _ := workflowDB(t)
	ctx := context.Background()
	wf, e := s.Create(ctx, "w", "A", "", "", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	node := NodeRunState{NodeID: "n", Status: NodeSuccess, Output: json.RawMessage(`1`)}
	for range 34 {
		r, e := s.CreateRun(ctx, wf.ID, "w", nil, nil)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.UpdateRunProgress(ctx, r.ID, []NodeRunState{node}); e != nil {
			t.Fatal(e)
		}
		p, n, e := s.MemoizedNodeSummary(r.ID, 0, node)
		if e != nil || n != len(p) {
			t.Fatal(p, n, e)
		}
		node.Output = json.RawMessage(`2`)
		p, _, e = s.MemoizedNodeSummary(r.ID, 0, node)
		want, _ := NodeSummary(node)
		if e != nil || string(p) != string(want) {
			t.Fatal("stale projection")
		}
	}
	if s.memo.Len() > 32 {
		t.Fatal("unbounded memo", s.memo.Len())
	}
}
func TestStoredNoneOutputDoesNotBecomeSatisfiedDependency(t *testing.T) {
	t.Parallel()
	var n NodeRunState
	if e := json.Unmarshal([]byte(`{"node_id":"n","status":"skipped","output":null}`), &n); e != nil {
		t.Fatal(e)
	}
	if n.Output != nil {
		t.Fatal("Option<Value>::None became a present output", string(n.Output))
	}
	var cp WorkflowCheckpoint
	if e := json.Unmarshal([]byte(`{"node_id":"n","loop_id":"l","iteration":0,"step_index":0,"kind":"log","name":"n","status":"pending","attempts":0,"input":null,"output":null,"updated_at":"2026-01-01T00:00:00Z"}`), &cp); e != nil {
		t.Fatal(e)
	}
	if cp.Output != nil {
		t.Fatal("checkpoint None output became present")
	}
}
func TestStorePublicationAndScheduleFailureRollbackBothRecords(t *testing.T) {
	t.Parallel()
	s, db := workflowDB(t)
	ctx := context.Background()
	wf, e := s.Create(ctx, "w", "A", "", "original", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	if e = db.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`CREATE TRIGGER fixture_reject_version BEFORE INSERT ON workflow_versions BEGIN SELECT RAISE(FAIL,'fixture version failure'); END`)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	edited := "changed"
	if _, e = s.Publish(ctx, wf.ID, PublishPatch{Instructions: &edited, Note: "edit"}); e == nil {
		t.Fatal("fixture failure ignored")
	}
	got, e := s.Get(ctx, wf.ID)
	if e != nil || got.Version != 1 || got.Instructions != "original" {
		t.Fatal("partial publication", got, e)
	}
	ts := NewTriggersStore(db)
	tr, e := ts.Create(ctx, NewWorkflowTrigger{WorkflowID: wf.ID, Kind: "schedule", Spec: json.RawMessage(`{"cadence":"interval","every_min":5}`), Enabled: true}, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = db.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`CREATE TRIGGER fixture_reject_run BEFORE INSERT ON workflow_runs BEGIN SELECT RAISE(FAIL,'fixture admission failure'); END`)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if _, e = ts.ClaimScheduledRun(ctx, tr, "w", nil, "2026-01-01T00:00:00Z"); e == nil {
		t.Fatal("insertion failure ignored")
	}
	gotTrigger, e := ts.Get(ctx, tr.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := bindingFields(gotTrigger.Spec)["last_run"]; ok {
		t.Fatal("cursor advanced without admitted run", string(gotTrigger.Spec))
	}
}
func TestStoreSummaryQueriesAvoidCorruptDefinitionAndRunBodies(t *testing.T) {
	t.Parallel()
	s, db := workflowDB(t)
	ctx := context.Background()
	wf, e := s.Create(ctx, "w", "A", "", "", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.CreateRun(ctx, wf.ID, "w", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.UpdateRun(ctx, r.ID, RunRunning, []NodeRunState{{NodeID: "n", Status: NodeSuccess}}, nil, false); e != nil {
		t.Fatal(e)
	}
	active, e := s.ListActiveRuns(ctx, "w")
	if e != nil || len(active) != 1 || active[0].NodesDone != 1 {
		t.Fatal(active, e)
	}
	if e = db.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE workflow_versions SET graph_json='bad' WHERE workflow_id=?", wf.ID)
		if e != nil {
			return e
		}
		_, e = tx.Exec("UPDATE workflow_runs SET nodes_json='invalid' WHERE id=?", r.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	head, e := s.RunHead(ctx, r.ID, false)
	if e != nil || head == nil || head.NodeCount != nil {
		t.Fatal(head, e)
	}
	versions, e := s.VersionSummaries(ctx, wf.ID, nil, 1000)
	if e != nil || len(versions) != 1 {
		t.Fatal(versions, e)
	}
	runs, e := NewProgressStore(db).RunSummaries(ctx, wf.ID)
	if e != nil || len(runs) != 1 {
		t.Fatal(runs, e)
	}
}
func TestStoreHistoryMissingVersionAndConservativePruning(t *testing.T) {
	t.Parallel()
	s, db := workflowDB(t)
	ctx := context.Background()
	wf, e := s.Create(ctx, "w", "A", "", "", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	missing, e := s.GetVersion(ctx, wf.ID, 99)
	if e != nil || missing != nil {
		t.Fatal("missing immutable version should be None", missing, e)
	}
	ids := []string{}
	for range 4 {
		r, e := s.CreateRun(ctx, wf.ID, "w", nil, nil)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.UpdateRun(ctx, r.ID, RunSuccess, nil, nil, true); e != nil {
			t.Fatal(e)
		}
		ids = append(ids, r.ID)
	}
	if e = db.WithWrite(ctx, func(tx *sql.Tx) error {
		for i, id := range ids {
			if _, e := tx.Exec("UPDATE workflow_runs SET started_at=? WHERE id=?", fmt.Sprintf("2020-01-0%dT00:00:00+00:00", i+1), id); e != nil {
				return e
			}
		}
		_, e := tx.Exec("UPDATE workflow_runs SET proof_pack_id='retained-proof' WHERE id=?", ids[0])
		return e
	}); e != nil {
		t.Fatal(e)
	}
	gone, e := s.PruneRuns(ctx, 1, 1)
	if e != nil || len(gone) != 2 {
		t.Fatal(gone, e)
	}
	if _, e = s.GetRun(ctx, ids[0]); e != nil {
		t.Fatal("proof-linked run pruned", e)
	}
	if _, e = s.GetRun(ctx, ids[3]); e != nil {
		t.Fatal("newest run pruned", e)
	}
}
func TestStoreCorruptNodesVisitsEarlyTypeBeforeLaterMalformedSyntax(t *testing.T) {
	t.Parallel()
	s, db := workflowDB(t)
	ctx := context.Background()
	wf, e := s.Create(ctx, "w", "A", "", "", Graph{}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.CreateRun(ctx, wf.ID, "w", nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = db.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE workflow_runs SET nodes_json=? WHERE id=?", `[{"node_id":3,"later":`, r.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	_, e = s.GetRun(ctx, r.ID)
	if e == nil || !strings.Contains(e.Error(), "invalid type: integer `3`, expected a string") {
		t.Fatal("whole-document decode hid source early type error", e)
	}
}
