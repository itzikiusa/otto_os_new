package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/agentrun"
	"otto/internal/automation"
	"otto/internal/core"
	"otto/internal/notifications"
	"otto/internal/proof"
	"otto/internal/secrets"
	"otto/internal/workflows"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type automationHostFixture struct {
	base    *reviewHostFixture
	options automationHostOptions
	runtime *automationRuntime
	handler http.Handler
}

func newAutomationHostFixture(t *testing.T) *automationHostFixture {
	t.Helper()
	f := newReviewHostFixture(t)
	notifications, e := composeNotifications(f.ctx, f.store, f.tokens, f.bus)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { notifications.Close() })
	workflows, e := composeWorkflows(f.ctx, f.store, f.tokens, f.policy, f.manager, f.providers, f.bus, f.options.Usage, workflowHostOptions{Home: f.opts.Home, APIOrigin: f.opts.APIOrigin, Git: f.options.Git, GitOptions: f.options.GitOptions})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(workflows.Close)
	o := automationHostOptions{Home: f.opts.Home, TempDir: t.TempDir(), Database: f.options.Database, Usage: f.options.Usage, Proof: f.options.Proof, Notifications: notifications, Workflows: workflows, Library: f.options.Library, Secrets: f.options.Secrets}
	r, e := composeAutomation(f.ctx, f.store, f.tokens, f.policy, f.manager, f.providers, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	h := dispatchAutomation(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	return &automationHostFixture{f, o, r, h}
}
func (f *automationHostFixture) goalBody(t *testing.T) string {
	t.Helper()
	raw, e := json.Marshal(map[string]any{"name": "private source goal", "repo_path": t.TempDir(), "definition": automation.GoalLoopDefinition{Title: "private", AcceptanceCriteria: []automation.AcceptanceCriterion{{ID: "private", Text: "inspect", Verify: "inspect private evidence", VerifyKind: "manual"}}}, "limits": automation.DefaultGoalLoopLimits(), "config": automation.DefaultGoalLoopConfig()})
	if e != nil {
		t.Fatal(e)
	}
	return string(raw)
}
func TestAutomationHostConcreteSourceRoutesAndBorrowedClose(t *testing.T) {
	f := newAutomationHostFixture(t)
	ws := f.base.session.WorkspaceID
	if f.runtime.transports == nil || !f.runtime.transports.Ready() || f.runtime.integrations == nil || f.runtime.secrets != f.options.Secrets || f.runtime.delivery == nil || !f.runtime.delivery.UsesStore(f.base.store) || f.runtime.notices == nil || f.runtime.scheduled == nil || f.runtime.goals == nil || f.runtime.roles == nil {
		t.Fatal("missing actual shared services")
	}
	if f.runtime.started || f.runtime.supervisor != nil {
		t.Fatal("construction activated producers")
	}
	scheduledPath := "/api/v1/workspaces/" + ws + "/scheduled-tasks"
	w := usageHostRequest(f.handler, "POST", scheduledPath, `{"name":"private scheduled","provider":"shell","prompt":"never run","enabled":false,"schedule":{"cadence":"interval","every_min":60},"destination":{"type":"none"}}`, f.base.token)
	status(t, w, 200)
	var task automation.ScheduledTask
	if e := json.Unmarshal(w.Body.Bytes(), &task); e != nil {
		t.Fatal(e)
	}
	goalPath := "/api/v1/workspaces/" + ws + "/goal-loops"
	w = usageHostRequest(f.handler, "POST", goalPath, f.goalBody(t), f.base.token)
	status(t, w, 200)
	var goal automation.GoalLoop
	if e := json.Unmarshal(w.Body.Bytes(), &goal); e != nil {
		t.Fatal(e)
	}
	status(t, usageHostRequest(f.handler, "GET", scheduledPath, "", f.base.token), 200)
	status(t, usageHostRequest(f.handler, "GET", goalPath, "", f.base.token), 200)
	status(t, usageHostRequest(f.handler, "HEAD", "/api/v1/goal-loops/"+goal.ID, "", f.base.token), 200)
	status(t, usageHostRequest(f.handler, "POST", "/api/v1/goal-loops/"+goal.ID+"/stop", "body is deliberately ignored", f.base.token), 200)
	status(t, usageHostRequest(f.handler, "DELETE", "/api/v1/scheduled-tasks/"+task.ID, "", f.base.token), 200)
	status(t, usageHostRequest(f.handler, "GET", goalPath+"/", "", f.base.token), 418)
	for _, routes := range [][]authRoute{automationScheduledRoutes, automationGoalRoutes} {
		for _, route := range routes {
			w = usageHostRequest(f.handler, "OPTIONS", strings.ReplaceAll(route.path, ":id", "private"), "", f.base.token)
			status(t, w, 405)
		}
	}
	if len(automationScheduledRoutes) != 9 || len(automationGoalRoutes) != 11 {
		t.Fatal("source template inventory")
	}
	f.runtime.Close()
	f.runtime.Close()
	status(t, usageHostRequest(f.handler, "GET", goalPath, "", f.base.token), 503)
	if e := f.base.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("closed borrowed store", e)
	}
	if _, e := f.base.manager.Get(context.Background(), f.base.session.ID); e != nil {
		t.Fatal("closed borrowed manager", e)
	}
	// Existing actual row +foreign actor fails ownership before any PTY, proving
	// this owner did not close/replace the borrowed shared turn service.
	foreign := f.base.usageHostFixture.owner
	foreign.ID = "private-foreign-actor"
	_, e := f.options.Database.assistant.turns.RunOwnedAgentTurn(context.Background(), agentrun.AgentTurn{User: foreign, Request: agentrun.TurnRequest{ExistingSessionID: &f.base.session.ID}})
	var domain core.Error
	if !errors.As(e, &domain) || domain.Kind != core.Forbidden {
		t.Fatal("closed borrowed turn service", e)
	}
}
func TestAutomationHostExplicitStartRecoversThenRunsOnlyActualLogWorkflow(t *testing.T) {
	t.Parallel()
	f := newAutomationHostFixture(t)
	ctx := context.Background()
	ws := f.base.session.WorkspaceID
	wf, e := f.options.Workflows.store.Create(ctx, ws, "private pure workflow", "", "", workflows.Graph{Nodes: []workflows.Node{{ID: "start", Kind: "manual_trigger"}, {ID: "log", Kind: "log"}}, Edges: []workflows.Edge{{ID: "next", Source: "start", Target: "log"}}}, f.base.usageHostFixture.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	tasks := automation.NewScheduledTasksRepo(f.base.store)
	input := automation.DefaultScheduledTask(ws, "private due workflow")
	input.Kind = "workflow"
	input.WorkflowID = &wf.ID
	input.CreatedBy = &f.base.usageHostFixture.owner.ID
	input.Schedule = json.RawMessage(`{"cadence":"once","run_at":"2000-01-01T00:00:00Z"}`)
	due, e := tasks.Create(ctx, input)
	if e != nil {
		t.Fatal(e)
	}
	old := automation.DefaultScheduledTask(ws, "private interrupted history")
	old.Enabled = false
	old.CreatedBy = &f.base.usageHostFixture.owner.ID
	oldTask, e := tasks.Create(ctx, old)
	if e != nil {
		t.Fatal(e)
	}
	oldRun, e := tasks.AdmitRun(ctx, oldTask, "manual")
	if e != nil {
		t.Fatal(e)
	}
	goals := automation.NewGoalLoopsRepo(f.base.store)
	goal, e := goals.Create(ctx, automation.NewGoalLoop{WorkspaceID: ws, Name: "private interrupted goal", RepoPath: t.TempDir(), CreatedBy: f.base.usageHostFixture.owner.ID, Definition: automation.GoalLoopDefinition{Title: "private"}, Limits: automation.DefaultGoalLoopLimits(), Config: automation.DefaultGoalLoopConfig()})
	if e != nil {
		t.Fatal(e)
	}
	if e = goals.UpdateRuntime(ctx, goal.ID, automation.GoalRunning, automation.PhasePlanning, 0, 0); e != nil {
		t.Fatal(e)
	}
	// No Start has occurred: these are real persisted old rows and a due task,
	// not fake active runtime slots. The only runnable kind is an actual log DAG.
	time.Sleep(100 * time.Millisecond)
	runs, e := tasks.ListRuns(ctx, due.ID, 10)
	if e != nil || len(runs) != 0 {
		t.Fatal("constructor ran copied due task", runs, e)
	}
	got, e := tasks.GetRun(ctx, oldRun.ID)
	if e != nil || got.Status != "running" {
		t.Fatal("constructor recovered rows", got, e)
	}
	if e = f.runtime.Start(ctx); e != nil {
		t.Fatal(e)
	}
	if e = f.runtime.Start(ctx); e != nil {
		t.Fatal("non-idempotent explicit start", e)
	}
	got, e = tasks.GetRun(ctx, oldRun.ID)
	if e != nil || got.Status != "error" {
		t.Fatal("startup did not recover actual interrupted run", got, e)
	}
	g, e := goals.Get(ctx, goal.ID)
	if e != nil || g.Status != automation.GoalPaused {
		t.Fatal("startup did not recover actual goal", g, e)
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		runs, e = tasks.ListRuns(ctx, due.ID, 10)
		if e != nil {
			t.Fatal(e)
		}
		if len(runs) == 1 && runs[0].Status == "ok" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(runs) != 1 || runs[0].Status != "ok" || runs[0].WorkflowRunID == nil || runs[0].ReportPath == nil {
		t.Fatal("explicit supervisor did not complete actual workflow", runs)
	}
	child, e := f.options.Workflows.store.GetRun(ctx, *runs[0].WorkflowRunID)
	if e != nil || child.Status != workflows.RunSuccess {
		t.Fatal(child, e)
	}
}
func TestAutomationHostRejectsMissingForeignAndValidationProfileBeforeWork(t *testing.T) {
	f := newAutomationHostFixture(t)
	compose := func(ctx context.Context, o automationHostOptions) (*automationRuntime, error) {
		return composeAutomation(ctx, f.base.store, f.base.tokens, f.base.policy, f.base.manager, f.base.providers, f.base.bus, o)
	}
	for _, which := range []string{"home", "temp", "database", "usage", "proof", "notifications", "workflows", "library", "secrets", "typednilsecrets", "uninitializedproof", "uninitializednotifications", "uninitializedworkflow"} {
		o := f.options
		switch which {
		case "home":
			o.Home = "relative"
		case "temp":
			o.TempDir = "relative"
		case "database":
			o.Database = nil
		case "usage":
			o.Usage = nil
		case "proof":
			o.Proof = nil
		case "notifications":
			o.Notifications = nil
		case "workflows":
			o.Workflows = nil
		case "library":
			o.Library = nil
		case "uninitializedproof":
			copy := proofBorrowerMetadata(o.Proof)
			copy.service = &proof.Service{}
			o.Proof = copy
		case "uninitializednotifications":
			copy := notificationsBorrowerMetadata(o.Notifications)
			copy.service = &notifications.Service{}
			o.Notifications = copy
		case "uninitializedworkflow":
			copy := workflowBorrowerMetadata(o.Workflows)
			copy.store = &workflows.Store{}
			o.Workflows = copy
		case "secrets":
			o.Secrets = nil
		case "typednilsecrets":
			var nilStore *secrets.FileStore
			o.Secrets = nilStore
		}
		if r, e := compose(context.Background(), o); e == nil {
			r.Close()
			t.Fatal(which)
		}
	}
	foreign := newNotificationHostFixture(t)
	foreignNotices := foreign.compose(t, context.Background())
	o := f.options
	o.Notifications = foreignNotices
	if r, e := compose(context.Background(), o); e == nil {
		r.Close()
		t.Fatal("foreign notification authority")
	}
	o = f.options
	wfCopy := workflowBorrowerMetadata(o.Workflows)
	wfCopy.store = workflows.NewStore(foreign.store)
	o.Workflows = wfCopy
	if r, e := compose(context.Background(), o); e == nil {
		r.Close()
		t.Fatal("foreign workflow database")
	}
	if r, e := composeAutomation(context.Background(), f.base.store, foreign.tokens, f.base.policy, f.base.manager, f.base.providers, f.base.bus, f.options); e == nil {
		r.Close()
		t.Fatal("foreign authentication authority")
	}
	if r, e := compose(nil, f.options); e == nil {
		r.Close()
		t.Fatal("nil lifetime")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if r, e := compose(canceled, f.options); e == nil {
		r.Close()
		t.Fatal("canceled lifetime")
	}
	dir, e := ownedStateDirectory(context.Background(), f.base.store)
	if e != nil {
		t.Fatal(e)
	}
	marker := filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY")
	if e := os.WriteFile(marker, []byte("private copied validation snapshot"), 0600); e != nil {
		t.Fatal(e)
	}
	if r, e := compose(context.Background(), f.options); e == nil {
		r.Close()
		t.Fatal("constructor adopted validation-only profile")
	}
	if e := f.runtime.Start(context.Background()); e == nil || !strings.Contains(e.Error(), "adoption") {
		t.Fatal("Start bypassed new validation marker", e)
	}
	if f.runtime.started || f.runtime.supervisor != nil {
		t.Fatal("refused Start claimed activation")
	}
}

type automationBlockedBody struct {
	entered, closed, release, readDone chan struct{}
	readOnce, closeOnce                sync.Once
}

func (b *automationBlockedBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.entered) })
	<-b.readDone
	return 0, io.ErrUnexpectedEOF
}
func (b *automationBlockedBody) Close() error {
	b.closeOnce.Do(func() { close(b.closed); <-b.release; close(b.readDone) })
	return nil
}
func TestAutomationHostCloseJoinsOriginalBodyBeforeServicesAndCallerCancellation(t *testing.T) {
	for _, caller := range []bool{false, true} {
		t.Run(map[bool]string{false: "owner", true: "caller"}[caller], func(t *testing.T) {
			f := newAutomationHostFixture(t)
			body := &automationBlockedBody{entered: make(chan struct{}), closed: make(chan struct{}), release: make(chan struct{}), readDone: make(chan struct{})}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			request := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.base.session.WorkspaceID+"/goal-loops", body).WithContext(ctx)
			request.Header.Set("Authorization", "Bearer "+f.base.token)
			request.Header.Set("Content-Type", "application/json")
			response := make(chan struct{})
			go func() { defer close(response); f.handler.ServeHTTP(httptest.NewRecorder(), request) }()
			select {
			case <-body.entered:
			case <-time.After(time.Second):
				close(body.release)
				t.Fatal("request never reached original body")
			}
			closed := make(chan struct{})
			if caller {
				cancel()
			}
			go func() { f.runtime.Close(); close(closed) }()
			select {
			case <-body.closed:
			case <-time.After(time.Second):
				close(body.release)
				t.Fatal("cancellation did not close accepted body")
			}
			select {
			case <-closed:
				close(body.release)
				t.Fatal("Close returned before Body.Close callback joined")
			default:
			}
			close(body.release)
			select {
			case <-response:
			case <-time.After(time.Second):
				t.Fatal("HTTP outlived Close")
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("Close did not join accepted body")
			}
		})
	}
}

// A real Reader pool wait parks startup after its source recovery writes. Close
// must cancel/join that admitted boot operation, not close any borrowed pool.
func TestAutomationHostCloseCancelsAndJoinsParkedStartup(t *testing.T) {
	f := newAutomationHostFixture(t)
	f.base.store.Reader.SetMaxOpenConns(1)
	conn, e := f.base.store.Reader.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	baseline := f.base.store.Reader.Stats().WaitCount
	started := make(chan error, 1)
	go func() { started <- f.runtime.Start(context.Background()) }()
	deadline := time.Now().Add(time.Second)
	for f.base.store.Reader.Stats().WaitCount == baseline && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f.base.store.Reader.Stats().WaitCount == baseline {
		conn.Close()
		t.Fatal("startup did not reach actual selected Reader wait")
	}
	closed := make(chan struct{})
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case e := <-started:
		if e == nil {
			t.Fatal("canceled startup claimed activation")
		}
	case <-time.After(time.Second):
		conn.Close()
		t.Fatal("startup outlived Close cancellation")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		conn.Close()
		t.Fatal("Close did not join startup")
	}
	if f.runtime.started || f.runtime.supervisor != nil {
		t.Fatal("interrupted startup published a supervisor")
	}
	if e = conn.Close(); e != nil {
		t.Fatal(e)
	}
	if e = f.base.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("closed borrowed selected pool", e)
	}
}

type automationUntouchedBody struct{ reads, closes int }

func (b *automationUntouchedBody) Read([]byte) (int, error) { b.reads++; return 0, io.EOF }
func (b *automationUntouchedBody) Close() error             { b.closes++; return nil }
func TestAutomationHostLateAdmissionLeavesCallerTransportUntouched(t *testing.T) {
	f := newAutomationHostFixture(t)
	f.runtime.Close()
	body := &automationUntouchedBody{}
	request := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.base.session.WorkspaceID+"/goal-loops", body)
	request.Header.Set("Authorization", "Bearer "+f.base.token)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, request)
	status(t, w, 503)
	if body.reads != 0 || body.closes != 0 {
		t.Fatal("refused request took caller body ownership", body)
	}
	if e := f.runtime.Start(context.Background()); e == nil {
		t.Fatal("closed runtime accepted startup")
	}
}

func automationRecoveryRows(t *testing.T, f *automationHostFixture) (string, string) {
	t.Helper()
	ctx := context.Background()
	owner := f.base.ownerID()
	ws := f.base.session.WorkspaceID
	task := automation.DefaultScheduledTask(ws, "private interrupted recovery")
	task.Enabled = false
	task.CreatedBy = &owner
	tasks := automation.NewScheduledTasksRepo(f.base.store)
	saved, e := tasks.Create(ctx, task)
	if e != nil {
		t.Fatal(e)
	}
	run, e := tasks.AdmitRun(ctx, saved, "manual")
	if e != nil {
		t.Fatal(e)
	}
	goals := automation.NewGoalLoopsRepo(f.base.store)
	goal, e := goals.Create(ctx, automation.NewGoalLoop{WorkspaceID: ws, Name: "private interrupted goal", RepoPath: t.TempDir(), CreatedBy: owner, Definition: automation.GoalLoopDefinition{Title: "private"}, Limits: automation.DefaultGoalLoopLimits(), Config: automation.DefaultGoalLoopConfig()})
	if e != nil {
		t.Fatal(e)
	}
	if e = goals.UpdateRuntime(ctx, goal.ID, automation.GoalRunning, automation.PhasePlanning, 0, 0); e != nil {
		t.Fatal(e)
	}
	return goal.ID, run.ID
}
func TestAutomationHostSeparateRecoveryIdempotenceDoesNotReapInterveningWork(t *testing.T) {
	f := newAutomationHostFixture(t)
	ctx := context.Background()
	goal, run := automationRecoveryRows(t, f)
	if e := f.runtime.RecoverGoals(ctx); e != nil {
		t.Fatal(e)
	}
	goals := automation.NewGoalLoopsRepo(f.base.store)
	tasks := automation.NewScheduledTasksRepo(f.base.store)
	g, e := goals.Get(ctx, goal)
	if e != nil || g.Status != automation.GoalPaused {
		t.Fatal(g, e)
	}
	r, e := tasks.GetRun(ctx, run)
	if e != nil || r.Status != "running" {
		t.Fatal("Goals crossed Scheduled boot boundary", r, e)
	}
	laterGoal, laterRun := automationRecoveryRows(t, f)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := f.runtime.RecoverGoals(ctx); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	g, e = goals.Get(ctx, laterGoal)
	if e != nil || g.Status != automation.GoalRunning {
		t.Fatal("repeated goal sweep reaped intervening work", g, e)
	}
	if e = f.runtime.RecoverScheduled(ctx); e != nil {
		t.Fatal(e)
	}
	r, e = tasks.GetRun(ctx, run)
	if e != nil || r.Status != "error" {
		t.Fatal(r, e)
	}
	r, e = tasks.GetRun(ctx, laterRun)
	if e != nil || r.Status != "error" {
		t.Fatal(r, e)
	}
	afterGoal, afterRun := automationRecoveryRows(t, f)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := f.runtime.RecoverScheduled(ctx); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if f.runtime.started || f.runtime.supervisor != nil {
		t.Fatal("recovery activated supervisors")
	}
	if e = f.runtime.Start(ctx); e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{laterGoal, afterGoal} {
		g, e = goals.Get(ctx, id)
		if e != nil || g.Status != automation.GoalRunning {
			t.Fatal("Start repeated completed goal recovery", g, e)
		}
	}
	r, e = tasks.GetRun(ctx, afterRun)
	if e != nil || r.Status != "running" {
		t.Fatal("Start repeated completed scheduled recovery", r, e)
	}
}
func TestAutomationHostSeparateRecoverySourceWarningsAreNonfatalAndConsumedOnce(t *testing.T) {
	for _, kind := range []string{"goals", "scheduled"} {
		t.Run(kind, func(t *testing.T) {
			f := newAutomationHostFixture(t)
			goal, run := automationRecoveryRows(t, f)
			table := "goal_loops"
			recover := f.runtime.RecoverGoals
			if kind == "scheduled" {
				table = "scheduled_task_runs"
				recover = f.runtime.RecoverScheduled
			}
			if _, e := f.base.store.Writer.Exec(`CREATE TRIGGER private_recovery_failure BEFORE UPDATE ON ` + table + ` BEGIN SELECT RAISE(ABORT,'private recovery failure'); END`); e != nil {
				t.Fatal(e)
			}
			if e := recover(context.Background()); e != nil {
				t.Fatal("source nonfatal recovery escaped", e)
			}
			if _, e := f.base.store.Writer.Exec(`DROP TRIGGER private_recovery_failure`); e != nil {
				t.Fatal(e)
			}
			if e := recover(context.Background()); e != nil {
				t.Fatal(e)
			}
			if kind == "goals" {
				g, e := automation.NewGoalLoopsRepo(f.base.store).Get(context.Background(), goal)
				if e != nil || g.Status != automation.GoalRunning {
					t.Fatal("warned once sweep retried", g, e)
				}
			} else {
				r, e := automation.NewScheduledTasksRepo(f.base.store).GetRun(context.Background(), run)
				if e != nil || r.Status != "running" {
					t.Fatal("warned once sweep retried", r, e)
				}
			}
		})
	}
}
func TestAutomationHostSeparateRecoveryCancelsAndJoinsPoolWait(t *testing.T) {
	for _, kind := range []string{"goals", "scheduled"} {
		t.Run(kind, func(t *testing.T) {
			f := newAutomationHostFixture(t)
			automationRecoveryRows(t, f)
			recover := f.runtime.RecoverGoals
			pool := f.base.store.Reader
			if kind == "scheduled" {
				recover = f.runtime.RecoverScheduled
				pool = f.base.store.Writer
			}
			if e := recover(nil); e == nil {
				t.Fatal("nil recovery context")
			}
			c, cancel := context.WithCancel(context.Background())
			cancel()
			if e := recover(c); !errors.Is(e, context.Canceled) {
				t.Fatal("lost explicit cancellation", e)
			}
			pool.SetMaxOpenConns(1)
			conn, e := pool.Conn(context.Background())
			if e != nil {
				t.Fatal(e)
			}
			defer conn.Close()
			before := pool.Stats().WaitCount
			done := make(chan error, 1)
			go func() { done <- recover(context.Background()) }()
			deadline := time.Now().Add(time.Second)
			for pool.Stats().WaitCount == before && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if pool.Stats().WaitCount == before {
				conn.Close()
				t.Fatal("recovery did not park on selected pool")
			}
			closed := make(chan struct{})
			go func() { f.runtime.Close(); close(closed) }()
			select {
			case e := <-done:
				if e == nil {
					t.Fatal("canceled recovery claimed completion")
				}
			case <-time.After(time.Second):
				conn.Close()
				t.Fatal("recovery outlived Close")
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				conn.Close()
				t.Fatal("Close did not join recovery")
			}
			if f.runtime.started || f.runtime.supervisor != nil {
				t.Fatal("recovery activated")
			}
			if e = recover(context.Background()); e == nil {
				t.Fatal("closed recovery accepted")
			}
		})
	}
}
func TestAutomationHostSeparateRecoveryRefusesValidationMarker(t *testing.T) {
	f := newAutomationHostFixture(t)
	goal, run := automationRecoveryRows(t, f)
	if e := os.WriteFile(filepath.Join(f.runtime.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, recover := range []func(context.Context) error{f.runtime.RecoverGoals, f.runtime.RecoverScheduled} {
		if e := recover(context.Background()); e == nil || !strings.Contains(e.Error(), "adoption") {
			t.Fatal(e)
		}
	}
	g, e := automation.NewGoalLoopsRepo(f.base.store).Get(context.Background(), goal)
	if e != nil || g.Status != automation.GoalRunning {
		t.Fatal(g, e)
	}
	r, e := automation.NewScheduledTasksRepo(f.base.store).GetRun(context.Background(), run)
	if e != nil || r.Status != "running" {
		t.Fatal(r, e)
	}
}
