package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/events"
	"strings"
	"sync"
	"testing"
	"time"
)

func triggerRuntimeFixture(t *testing.T) (*TriggerRuntime, *Service, *Store) {
	t.Helper()
	s, store, _, _ := workflowService(t)
	runtime, e := NewTriggerRuntime(context.Background(), s, TriggerRuntimeOptions{})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runtime.Close)
	return runtime, s, store
}
func triggerWorkflow(t *testing.T, store *Store, workspace string, parked bool) Workflow {
	t.Helper()
	kind := "log"
	if parked {
		kind = "human_approval"
	}
	wf, e := store.Create(context.Background(), workspace, "Triggered", "", "", Graph{Nodes: []Node{{ID: "start", Kind: "manual_trigger"}, {ID: "end", Kind: kind}}, Edges: []Edge{{ID: "a", Source: "start", Target: "end"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	return wf
}
func createRuntimeTrigger(t *testing.T, s *Service, wf Workflow, kind, raw string) WorkflowTrigger {
	t.Helper()
	v, e := s.o.Triggers.Create(context.Background(), NewWorkflowTrigger{WorkflowID: wf.ID, Kind: kind, Enabled: true, Spec: json.RawMessage(raw)}, nil)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func triggerRuns(t *testing.T, store *Store, id string) []WorkflowRun {
	t.Helper()
	v, e := store.ListRuns(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestWorkflowTriggerSourceInputAndTypedEventRules(t *testing.T) {
	t.Parallel()
	raw := triggerRunInput(json.RawMessage(`{"prompt":"summarise","result_channel":"slack","result_chat":"C1","result_thread":"  ","result_webhook":"https://fixture.invalid","working_directory":"~/forbidden","repos":["no"]}`), "schedule", "")
	fields := bindingFields(raw)
	if string(fields["trigger"]) != `"schedule"` || string(fields["prompt"]) != `"summarise"` || string(fields["result_chat"]) != `"C1"` || fields["working_directory"] != nil || fields["repos"] != nil || fields["result_thread"] != nil {
		t.Fatal(string(raw))
	}
	if string(triggerRunInput(json.RawMessage(`{"prompt":"  "}`), "schedule", "")) != `{"trigger":"schedule"}` {
		t.Fatal("blank prompt forwarded")
	}
	for _, tc := range []struct {
		filter, payload string
		want            bool
	}{
		{`null`, `{}`, true}, {`[]`, `{}`, true}, {`{}`, `{}`, true},
		{`{"missing":null}`, `{}`, false}, {`{"x":null}`, `{"x":null}`, true},
		{`{"x":{"a":1,"b":2}}`, `{"x":{"b":2,"a":1}}`, true},
		{`{"x":1}`, `{"x":1.0}`, false},
		{`{"x":18446744073709551615}`, `{"x":18446744073709551614}`, false},
	} {
		if got := triggerFilterMatches(json.RawMessage(tc.filter), json.RawMessage(tc.payload)); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	for _, ev := range []events.Event{events.ReviewChanged{WorkspaceID: "w"}, events.BudgetExceeded{WorkspaceID: "w"}, events.ProductChanged{WorkspaceID: "w"}, events.SwarmStatus{WorkspaceID: "w"}, events.ImprovementRunFinished{WorkspaceID: "w"}, events.InsightReady{}} {
		kind, workspace := triggerEventKind(ev)
		if kind != ev.TypeName() {
			t.Fatal(kind, ev.TypeName())
		}
		if kind == "insight_ready" {
			if workspace != nil {
				t.Fatal(workspace)
			}
		} else if workspace == nil || *workspace != "w" {
			t.Fatal(workspace)
		}
	}
	if kind, _ := triggerEventKind(events.WorkflowRunUpdated{}); kind != "" {
		t.Fatal("recursive workflow event enabled")
	}
}
func TestWorkflowScheduleTriggerActualAdmissionCursorAndActiveGuard(t *testing.T) {
	t.Parallel()
	runtime, s, store := triggerRuntimeFixture(t)
	wf := triggerWorkflow(t, store, "w", true)
	now, e := chronotime.ParseRFC3339("2026-10-24T12:00:00Z")
	if e != nil {
		t.Fatal(e)
	}
	trigger := createRuntimeTrigger(t, s, wf, "schedule", `{"cadence":"interval","every_min":5,"last_run":"2026-10-24T11:54:00Z","prompt":"real","result_chat":"C1","working_directory":"/not-copied"}`)
	if _, e := store.db.Writer.Exec(`UPDATE workflow_triggers SET created_at='2026-10-24T11:00:00Z',armed_at='2026-10-24T11:00:00Z' WHERE id=?`, trigger.ID); e != nil {
		t.Fatal(e)
	}
	if e := runtime.TickSchedules(context.Background(), now); e != nil {
		t.Fatal(e)
	}
	runs := triggerRuns(t, store, wf.ID)
	if len(runs) != 1 {
		t.Fatal(runs)
	}
	eventually(t, func() bool {
		r, e := store.GetRun(context.Background(), runs[0].ID)
		return e == nil && r.WaitingApproval
	})
	later, _ := chronotime.ParseRFC3339("2026-10-24T12:10:00Z")
	if e := runtime.TickSchedules(context.Background(), later); e != nil {
		t.Fatal(e)
	}
	after, e := s.o.Triggers.Get(context.Background(), trigger.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(triggerRuns(t, store, wf.ID)) != 1 || !strings.Contains(string(after.Spec), `"last_run":"2026-10-24T12:00:00+00:00"`) {
		t.Fatal(string(after.Spec))
	}
	r, e := store.GetRun(context.Background(), runs[0].ID)
	if e != nil {
		t.Fatal(e)
	}
	if fields := bindingFields(r.Input); string(fields["trigger"]) != `"schedule"` || string(fields["prompt"]) != `"real"` || fields["working_directory"] != nil {
		t.Fatal(string(r.Input))
	}
}
func TestWorkflowEventTriggerActualScopeFilterAndAtomicStorm(t *testing.T) {
	t.Parallel()
	runtime, s, store := triggerRuntimeFixture(t)
	if _, e := store.db.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('other','Other','/other','2026-01-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	wf := triggerWorkflow(t, store, "w", true)
	other := triggerWorkflow(t, store, "other", true)
	createRuntimeTrigger(t, s, wf, "event", `{"event_kind":"review_changed","filter_json":{"status":"done"},"prompt":"inspect","result_channel":"slack","result_chat":"C1"}`)
	createRuntimeTrigger(t, s, other, "event", `{"event_kind":"review_changed"}`)
	if e := runtime.HandleEvent(context.Background(), events.ReviewChanged{WorkspaceID: "w", Status: "running"}); e != nil {
		t.Fatal(e)
	}
	if len(triggerRuns(t, store, wf.ID)) != 0 {
		t.Fatal("filter did not reject")
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := runtime.HandleEvent(context.Background(), events.ReviewChanged{WorkspaceID: "w", ReviewID: "review", Status: "done"}); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	runs := triggerRuns(t, store, wf.ID)
	if len(runs) != 1 || len(triggerRuns(t, store, other.ID)) != 0 {
		t.Fatal(runs)
	}
	fields := bindingFields(runs[0].Input)
	if string(fields["event_kind"]) != `"review_changed"` || string(fields["prompt"]) != `"inspect"` || fields["review_id"] != nil {
		t.Fatal(string(runs[0].Input))
	}
	global := triggerWorkflow(t, store, "other", false)
	createRuntimeTrigger(t, s, global, "event", `{"event_kind":"insight_ready"}`)
	if e := runtime.HandleEvent(context.Background(), events.InsightReady{}); e != nil {
		t.Fatal(e)
	}
	globals := triggerRuns(t, store, global.ID)
	if len(globals) != 1 {
		t.Fatal(globals)
	}
	if got := awaitWorkflow(t, store, globals[0].ID); got.Status != RunSuccess {
		t.Fatal(got)
	}
}
func TestWorkflowTriggerStartOwnsRealBusAndCloseCancelsAndJoins(t *testing.T) {
	t.Parallel()
	runtime, s, store := triggerRuntimeFixture(t)
	wf := triggerWorkflow(t, store, "w", false)
	createRuntimeTrigger(t, s, wf, "event", `{"event_kind":"review_changed"}`)
	if e := runtime.Start(); e != nil {
		t.Fatal(e)
	}
	if _, e := s.o.Events.Publish(events.ReviewChanged{WorkspaceID: "w", Status: "done"}); e != nil {
		t.Fatal(e)
	}
	eventually(t, func() bool { return len(triggerRuns(t, store, wf.ID)) == 1 })
	if got := awaitWorkflow(t, store, triggerRuns(t, store, wf.ID)[0].ID); got.Status != RunSuccess {
		t.Fatal(got)
	}
	runtime.Close()
	if e := runtime.Start(); e == nil {
		t.Fatal("closed trigger runtime restarted")
	}
	if e := runtime.HandleEvent(context.Background(), events.ReviewChanged{WorkspaceID: "w"}); e == nil {
		t.Fatal("closed runtime admitted event")
	}
	if _, e := s.o.Events.Publish(events.ReviewChanged{WorkspaceID: "w"}); e != nil {
		t.Fatal("runtime closed borrowed bus", e)
	}
	// The workflow service is borrowed and remains usable after trigger shutdown.
	if _, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)}); e != nil {
		t.Fatal(e)
	}
}
func TestWorkflowTriggerCloseCancelsWriterWaitBeforeReturning(t *testing.T) {
	t.Parallel()
	runtime, s, store := triggerRuntimeFixture(t)
	wf := triggerWorkflow(t, store, "w", false)
	createRuntimeTrigger(t, s, wf, "event", `{"event_kind":"review_changed"}`)
	store.db.Writer.SetMaxOpenConns(1)
	baselineWaits := store.db.Writer.Stats().WaitCount
	held, e := store.db.Writer.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer held.Close()
	returned := make(chan error, 1)
	go func() { returned <- runtime.HandleEvent(context.Background(), events.ReviewChanged{WorkspaceID: "w"}) }()
	eventually(t, func() bool { return store.db.Writer.Stats().WaitCount > baselineWaits })
	closed := make(chan struct{})
	go func() { runtime.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("trigger runtime Close did not cancel/join blocked actual admission")
	}
	select {
	case <-returned:
	default:
		t.Fatal("trigger call outlived Close")
	}
	if len(triggerRuns(t, store, wf.ID)) != 0 {
		t.Fatal("shutdown admitted work")
	}
}

func TestWorkflowTriggerSchedulerImmediateAndSourceSixtySecondTimer(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	clock := newFakeClock()
	clock.mu.Lock()
	clock.now = time.Now().UTC()
	clock.mu.Unlock()
	runtime, e := NewTriggerRuntime(context.Background(), s, TriggerRuntimeOptions{Clock: clock})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runtime.Close)
	createOnce := func(at time.Time) Workflow {
		wf := triggerWorkflow(t, store, "w", false)
		spec, _ := json.Marshal(map[string]any{"cadence": "once", "run_at": at.Format(time.RFC3339Nano)})
		createRuntimeTrigger(t, s, wf, "schedule", string(spec))
		return wf
	}
	first := createOnce(clock.Now().Add(-time.Minute))
	if e := runtime.Start(); e != nil {
		t.Fatal(e)
	}
	eventually(t, func() bool { return len(triggerRuns(t, store, first.ID)) == 1 })
	if got := awaitWorkflow(t, store, triggerRuns(t, store, first.ID)[0].ID); got.Status != RunSuccess {
		t.Fatal(got)
	}
	eventually(t, func() bool { return clock.hasTimer(TriggerScanInterval) })
	second := createOnce(clock.Now().Add(30 * time.Second))
	clock.advance(59 * time.Second)
	if len(triggerRuns(t, store, second.ID)) != 0 {
		t.Fatal("scheduler scanned before source60s timer")
	}
	clock.advance(time.Second)
	eventually(t, func() bool { return len(triggerRuns(t, store, second.ID)) == 1 })
	if got := awaitWorkflow(t, store, triggerRuns(t, store, second.ID)[0].ID); got.Status != RunSuccess {
		t.Fatal(got)
	}
	runtime.Close()
	if clock.hasTimer(TriggerScanInterval) {
		t.Fatal("scheduler timer survived Close")
	}
}
func TestWorkflowTriggerRealBusLagContinuesWithoutRecursiveWorkflowEvents(t *testing.T) {
	t.Parallel()
	runtime, s, store := triggerRuntimeFixture(t)
	first := triggerWorkflow(t, store, "w", true)
	createRuntimeTrigger(t, s, first, "event", `{"event_kind":"review_changed"}`)
	afterLag := triggerWorkflow(t, store, "w", false)
	createRuntimeTrigger(t, s, afterLag, "event", `{"event_kind":"insight_ready"}`)
	store.db.Writer.SetMaxOpenConns(1)
	baselineWaits := store.db.Writer.Stats().WaitCount
	held, e := store.db.Writer.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer held.Close()
	if e := runtime.Start(); e != nil {
		t.Fatal(e)
	}
	if _, e := s.o.Events.Publish(events.ReviewChanged{WorkspaceID: "w"}); e != nil {
		t.Fatal(e)
	}
	eventually(t, func() bool { return store.db.Writer.Stats().WaitCount > baselineWaits })
	for range 300 {
		if _, e := s.o.Events.Publish(events.Notice{Title: "actual ring pressure"}); e != nil {
			t.Fatal(e)
		}
	}
	if e := held.Close(); e != nil {
		t.Fatal(e)
	}
	eventually(t, func() bool {
		runs := triggerRuns(t, store, first.ID)
		if len(runs) != 1 {
			return false
		}
		r, e := store.GetRun(context.Background(), runs[0].ID)
		return e == nil && r.WaitingApproval
	})
	if _, e := s.o.Events.Publish(events.InsightReady{Period: "fixture"}); e != nil {
		t.Fatal(e)
	}
	eventually(t, func() bool { return len(triggerRuns(t, store, afterLag.ID)) == 1 })
	if got := awaitWorkflow(t, store, triggerRuns(t, store, afterLag.ID)[0].ID); got.Status != RunSuccess {
		t.Fatal(got)
	}
	if len(triggerRuns(t, store, first.ID)) != 1 {
		t.Fatal("run events recursively triggered a workflow")
	}
}

func TestSourceCancelledWorkflowScheduleTickPreservesUnclaimedOccurrence(t *testing.T) {
	t.Parallel()
	runtime, s, store := triggerRuntimeFixture(t)
	wf := triggerWorkflow(t, store, "w", false)
	trigger := createRuntimeTrigger(t, s, wf, "schedule", `{"cadence":"once","run_at":"2026-01-01T00:00:00Z"}`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	now, _ := chronotime.ParseRFC3339("2026-10-24T12:00:00Z")
	if e := runtime.TickSchedules(ctx, now); e != nil {
		t.Fatal("source cancelled tick is a successful no-op", e)
	}
	if len(triggerRuns(t, store, wf.ID)) != 0 {
		t.Fatal("cancelled tick admitted run")
	}
	current, e := s.o.Triggers.Get(context.Background(), trigger.ID)
	if e != nil {
		t.Fatal(e)
	}
	if string(current.Spec) != string(trigger.Spec) {
		t.Fatal("cancelled tick changed trigger spec", string(current.Spec), string(trigger.Spec))
	}
}
func TestSourceWorkflowScheduleTickCanceledDuringActualDatabaseWaitDoesNotAdmit(t *testing.T) {
	t.Parallel()
	runtime, s, store := triggerRuntimeFixture(t)
	wf := triggerWorkflow(t, store, "w", false)
	trigger := createRuntimeTrigger(t, s, wf, "schedule", `{"cadence":"once","run_at":"2026-01-01T00:00:00Z"}`)
	store.db.Reader.SetMaxOpenConns(1)
	base := store.db.Reader.Stats().WaitCount
	held, e := store.db.Reader.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer held.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now, _ := chronotime.ParseRFC3339("2026-10-24T12:00:00Z")
	if !scheduleTriggerDue(trigger, now) {
		t.Fatal("source fixture is not due")
	}
	returned := make(chan error, 1)
	go func() { returned <- runtime.TickSchedules(ctx, now) }()
	eventually(t, func() bool { return store.db.Reader.Stats().WaitCount > base })
	cancel()
	select {
	case e := <-returned:
		if e != nil {
			t.Fatal("source cancelled scheduler wait is a successful no-op", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled actual DB wait not retired")
	}
	held.Close()
	if len(triggerRuns(t, store, wf.ID)) != 0 {
		t.Fatal("cancelled DB wait admitted run")
	}
	current, e := s.o.Triggers.Get(context.Background(), trigger.ID)
	if e != nil {
		t.Fatal(e)
	}
	if string(current.Spec) != string(trigger.Spec) {
		t.Fatal("cancelled DB wait changed trigger spec", string(current.Spec), string(trigger.Spec))
	}
}

func TestWorkflowScheduleEditedDeliveryRefusesStaleClaim(t *testing.T) {
	t.Parallel()
	_, service, store := triggerRuntimeFixture(t)
	ctx := context.Background()
	wf := triggerWorkflow(t, store, "w", false)
	captured := createRuntimeTrigger(t, service, wf, "schedule", `{"cadence":"interval","every_min":5,"last_run":"2025-12-01T09:00:00Z","result_channel":"slack","result_chat":"old-fixture-destination"}`)
	edit := json.RawMessage(`{"cadence":"interval","every_min":5,"result_channel":"slack","result_chat":"current-fixture-destination"}`)
	current, err := service.o.Triggers.Update(ctx, captured.ID, &edit, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if current.AdmissionGeneration != captured.AdmissionGeneration+1 ||
		current.ArmedAt == nil || captured.ArmedAt == nil ||
		current.ArmedAt.RFC3339() != captured.ArmedAt.RFC3339() {
		t.Fatal("delivery-only edit must invalidate a captured claim without rearming the schedule")
	}
	lastRun := func(trigger WorkflowTrigger) string {
		text, _ := stringSpec(bindingFields(trigger.Spec), "last_run")
		return text
	}
	if lastRun(current) != lastRun(captured) {
		t.Fatal("delivery-only edit moved the stored cursor")
	}
	// A semantically identical spec in a different key order is not an
	// eligibility change unless the host records a new spec author.
	reordered := json.RawMessage(`{"result_chat":"current-fixture-destination","result_channel":"slack","every_min":5,"cadence":"interval"}`)
	same, err := service.o.Triggers.Update(ctx, captured.ID, &reordered, nil, nil)
	if err != nil || same.AdmissionGeneration != current.AdmissionGeneration {
		t.Fatalf("unchanged eligibility moved generation: %v", err)
	}
	latest, err := service.o.Triggers.Update(ctx, captured.ID, &reordered, nil, strPtr("u"))
	if err != nil || latest.AdmissionGeneration != same.AdmissionGeneration+1 {
		t.Fatalf("recording a spec author did not invalidate the captured claim: %v", err)
	}
	const now = "2025-12-01T09:05:00Z"
	attempt := func(snapshot WorkflowTrigger) *WorkflowRun {
		t.Helper()
		input := triggerRunInput(snapshot.Spec, "schedule", "")
		run, err := service.o.Triggers.ClaimScheduledRun(ctx, snapshot, wf.WorkspaceID, input, now)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	if attempt(captured) != nil || attempt(same) != nil || len(triggerRuns(t, store, wf.ID)) != 0 {
		t.Fatal("stale trigger was admitted")
	}
	saved, err := service.o.Triggers.Get(ctx, captured.ID)
	if err != nil || lastRun(saved) != lastRun(captured) {
		t.Fatalf("stale admission consumed the occurrence: %v", err)
	}
	run := attempt(latest)
	if run == nil || run.Status != RunPending || string(bindingFields(run.Input)["result_chat"]) != `"current-fixture-destination"` {
		t.Fatalf("fresh claim did not persist the current destination: %v", run)
	}
	if attempt(latest) != nil || len(triggerRuns(t, store, wf.ID)) != 1 {
		t.Fatal("current occurrence was admitted twice")
	}
}
