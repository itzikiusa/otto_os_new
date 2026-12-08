package dbviewer

import (
	"context"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"strings"
	"testing"
	"time"
)

func waitMultiRun(t *testing.T, s *Service, user, id, status string) MultiRunJobView {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		v := mustValue(s.MultiRunGetSince(user, false, id, nil))
		if v.Status == status {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %+v want %s", v, status)
		}
		time.Sleep(time.Millisecond)
	}
}
func TestMultiRunJobRealRedisHistoryOwnershipDeltasAndCopiedResult(t *testing.T) {
	s, id, _ := queryFixture(t, false)
	start, plan, e := s.MultiRunStart(context.Background(), "alice", StartMultiRunRequest{MultiRunSpec: MultiRunSpec{Statement: "GET :key", Targets: []MultiRunTarget{{ConnectionID: id}}, Params: []MultiRunParam{{Name: "key", Values: []string{"a", "b"}, Type: "string", Escape: true}}}, StopOnError: true})
	mustOK(t, e)
	if len(plan.Runs) != 2 || start.Status != "running" {
		t.Fatal(start, plan)
	}
	done := waitMultiRun(t, s, "alice", start.ID, "done")
	if done.Summary.OK != 2 || done.Seq < 5 {
		t.Fatal(done)
	}
	item := mustValue(s.MultiRunItem("alice", false, start.ID, 0))
	if item.Result == nil || item.Item.Status != "ok" || item.Item.RowCount == nil || *item.Item.RowCount != 1 {
		t.Fatal(item)
	}
	item.Result.Rows[0][0] = "mutated"
	again := mustValue(s.MultiRunItem("alice", false, start.ID, 0))
	if again.Result.Rows[0][0] == "mutated" {
		t.Fatal("shared retained rows")
	}
	_, e = s.MultiRunGetSince("bob", false, start.ID, nil)
	assertErrorKind(t, e, core.NotFound, "multi-run")
	if len(s.MultiRunList("bob", false)) != 0 || len(s.MultiRunList("root", true)) != 1 {
		t.Fatal("job list privacy")
	}
	delta := mustValue(s.MultiRunGetSince("alice", false, start.ID, &done.Seq))
	if !delta.Partial || len(delta.Targets) != 0 || len(delta.Items) != 0 {
		t.Fatal(delta)
	}
	future := done.Seq + 1
	full := mustValue(s.MultiRunGetSince("alice", false, start.ID, &future))
	if full.Partial || len(full.Items) != 2 {
		t.Fatal(full)
	}
	var history int
	mustOK(t, s.pool.Reader.QueryRow(`SELECT COUNT(*) FROM db_query_history WHERE connection_id=?`, id).Scan(&history))
	if history != 2 {
		t.Fatal(history)
	}
	cancelled := mustValue(s.MultiRunCancel("alice", false, start.ID))
	if cancelled.Status != "done" || cancelled.Seq != done.Seq {
		t.Fatal("finished cancel changed job", cancelled)
	}
}
func TestMultiRunJobStopsPendingAfterFirstFailure(t *testing.T) {
	s, id, _ := queryFixture(t, false)
	start, _, e := s.MultiRunStart(context.Background(), "alice", StartMultiRunRequest{MultiRunSpec: MultiRunSpec{Statement: "NO_SUCH_COMMAND :v", Targets: []MultiRunTarget{{ConnectionID: id}}, Params: []MultiRunParam{{Name: "v", Values: []string{"a", "b", "c"}, Type: "string", Escape: true}}}, StopOnError: true})
	mustOK(t, e)
	done := waitMultiRun(t, s, "alice", start.ID, "done")
	if done.Summary.Failed != 1 || done.Summary.Skipped != 2 {
		t.Fatal(done)
	}
}
func TestMultiRunJobCancellationStopsNativeAndPending(t *testing.T) {
	s, id, peer := queryFixture(t, true)
	start, _, e := s.MultiRunStart(context.Background(), "alice", StartMultiRunRequest{MultiRunSpec: MultiRunSpec{Statement: "GET :v", Targets: []MultiRunTarget{{ConnectionID: id}}, Params: []MultiRunParam{{Name: "v", Values: []string{"a", "b"}, Type: "string", Escape: true}}}, StopOnError: true})
	mustOK(t, e)
	select {
	case <-peer.entered:
	case <-time.After(time.Second):
		t.Fatal("native query not entered")
	}
	cancel := mustValue(s.MultiRunCancel("alice", false, start.ID))
	if cancel.Summary.Cancelled < 1 {
		t.Fatal(cancel)
	}
	done := waitMultiRun(t, s, "alice", start.ID, "cancelled")
	if done.Summary.Cancelled != 2 {
		t.Fatal(done)
	}
}

func TestMultiRunStartRejectsChangedPreviewReadonlyWritesAndAgentConfirmation(t *testing.T) {
	s, id, _ := queryFixture(t, false)
	bad := "outdated-preview"
	for _, tc := range []struct {
		req    StartMultiRunRequest
		kind   core.Kind
		detail string
	}{
		{StartMultiRunRequest{MultiRunSpec: MultiRunSpec{Statement: "GET x", Targets: []MultiRunTarget{{ConnectionID: id}}}, PlanHash: &bad}, core.Conflict, "plan_changed:"},
		{StartMultiRunRequest{MultiRunSpec: MultiRunSpec{Statement: "SET x y", Targets: []MultiRunTarget{{ConnectionID: id}}, ReadOnly: true}}, core.Forbidden, "read_only:"},
	} {
		_, _, e := s.MultiRunStart(context.Background(), "alice", tc.req)
		assertErrorKind(t, e, tc.kind, tc.detail)
	}
	_, e := s.pool.Writer.Exec(`UPDATE connections SET environment='prod' WHERE id=?`, id)
	mustOK(t, e)
	spec := MultiRunSpec{Statement: "SET x y", Targets: []MultiRunTarget{{ConnectionID: id}}}
	_, _, e = s.MultiRunStart(context.Background(), "alice", StartMultiRunRequest{MultiRunSpec: spec})
	assertErrorKind(t, e, core.Conflict, "write_blocked:")
	_, _, e = s.MultiRunStart(context.Background(), "alice", StartMultiRunRequest{MultiRunSpec: spec, ConfirmWrite: true})
	assertErrorKind(t, e, core.Forbidden, "an agent session's credential")
	if len(s.MultiRunList("root", true)) != 0 {
		t.Fatal("refused start published a job")
	}
}
func TestMultiRunResultBudgetDropsRowsPreservingStatusAndCounts(t *testing.T) {
	s, id, _ := queryFixture(t, false)
	j := &multiRunJob{user: "alice", status: "running", cancel: make(chan struct{}), bytes: multiRunJobMaxBytes, items: []multiRunJobItem{{view: MultiRunItemView{Status: "pending"}, connection: id, queryID: "budget-owned-query", statement: "GET x"}}}
	s.runMultiRunItem(context.Background(), j, 0, model.QueryRequest{})
	item := j.items[0]
	if item.result != nil || item.view.HasResult || !item.view.ResultDropped || item.view.Status != "ok" || item.view.RowCount == nil || *item.view.RowCount != 1 {
		t.Fatal(item)
	}
}

type blockingAdmissionSecret struct{ entered, release chan struct{} }

func (b *blockingAdmissionSecret) Get(string) (string, bool, error) {
	close(b.entered)
	<-b.release
	return "fixture-password", true, nil
}
func (*blockingAdmissionSecret) Put(string, string) error { panic("read-only fixture") }
func (*blockingAdmissionSecret) Delete(string) error      { panic("read-only fixture") }
func TestCancelledWaiterCannotRegisterDetachedQueryAfterCancelLookup(t *testing.T) {
	s, id, peer := queryFixture(t, true)
	backend := &blockingAdmissionSecret{entered: make(chan struct{}), release: make(chan struct{})}
	s.secrets = newSecretReader(backend, time.Now)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	qid := "late-registration-owned-query"
	done := make(chan error, 1)
	go func() {
		_, e := s.Run(ctx, id, "alice", model.QueryRequest{Statement: "GET x", QueryID: &qid})
		done <- e
	}()
	select {
	case <-backend.entered:
	case <-time.After(time.Second):
		t.Fatal("credential resolution not entered")
	}
	cancel()
	out := mustValue(s.Cancel(context.Background(), id, "alice", qid))
	if out.Status != CancelNotRunning {
		t.Fatal(out)
	}
	close(backend.release)
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("canceled run succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("canceled waiter stuck")
	}
	select {
	case <-peer.entered:
		t.Fatal("canceled query registered after cancellation lookup and started native execution")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestMultiRunJobUsesSourceExplicitUTCTimestamps(t *testing.T) {
	s, id, _ := queryFixture(t, false)
	start, _, e := s.MultiRunStart(context.Background(), "alice", StartMultiRunRequest{MultiRunSpec: MultiRunSpec{Statement: "GET x", Targets: []MultiRunTarget{{ConnectionID: id}}}})
	mustOK(t, e)
	if !strings.HasSuffix(start.CreatedAt, "+00:00") {
		t.Fatal("source chrono to_rfc3339 uses explicit UTC offset", start.CreatedAt)
	}
	done := waitMultiRun(t, s, "alice", start.ID, "done")
	if done.FinishedAt == nil || !strings.HasSuffix(*done.FinishedAt, "+00:00") {
		t.Fatal(done.FinishedAt)
	}
}
