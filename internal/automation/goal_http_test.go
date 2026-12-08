package automation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/meta"
	"otto/internal/proof"
	"otto/internal/usage/budget"
	"otto/internal/usage/reportmodel"
	"strings"
	"testing"
	"time"
)

// No configuration means source budget checks must return before querying
// spend. This private sentinel panics if a regression tries a fabricated read.
type goalUnusedSpend struct{}

func (goalUnusedSpend) SessionTotals(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error) {
	panic("unconfigured goal budget queried spend")
}
func (goalUnusedSpend) SessionTotalsForBudget(context.Context, uint32, bool) ([]reportmodel.SessionTotals, error) {
	panic("unconfigured goal budget queried spend")
}
func (goalUnusedSpend) SessionTotalsBackground(context.Context, uint32, bool) ([]reportmodel.SessionTotals, bool) {
	panic("unconfigured goal budget queried spend")
}

type goalHTTPFixture struct {
	base    *scheduledHTTPFixture
	service *GoalService
	repo    *GoalLoopsRepo
	options GoalHTTPOptions
	h       http.Handler
	budget  *budget.Service
}

func goalHTTPSetup(t *testing.T) *goalHTTPFixture {
	t.Helper()
	f := scheduledHTTPSetup(t)
	ctx := context.Background()
	repo := NewGoalLoopsRepo(f.o.Tasks.store)
	roles, e := NewGoalRoles(ctx, GoalRoleOptions{Goals: repo, Manager: f.o.Manager, Runs: f.o.Runs, Providers: f.o.Providers, Workspaces: f.o.Workspaces, Registry: NewGoalRegistry(), ProviderRegistry: meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }}), TempDir: t.TempDir()})
	must(t, e)
	t.Cleanup(roles.Close)
	ps, e := proof.New(proof.Options{Store: repo.store, Events: f.o.Events})
	must(t, e)
	service, e := NewGoalService(ctx, GoalOptions{Roles: roles, Proof: ps, Events: f.o.Events, Notices: f.o.Notices, DataDir: f.o.DataDir})
	must(t, e)
	t.Cleanup(service.Close)
	budgets, e := budget.New(repo.store, goalUnusedSpend{})
	must(t, e)
	o := GoalHTTPOptions{Service: service, Budget: budgets, Resolve: f.options.Resolve, Policy: NewGoalHTTPPolicy(repo.store, func(*http.Request, auth.Context, string) error { return nil })}
	h, e := NewGoalHTTP(o)
	must(t, e)
	return &goalHTTPFixture{f, service, repo, o, h, budgets}
}
func (f *goalHTTPFixture) call(t *testing.T, who, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
	r.Header.Set("Authorization", "Bearer "+f.base.tokens[who])
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func goalCreateBody(t *testing.T, config GoalLoopConfig) string {
	t.Helper()
	raw, e := sourceJSON(map[string]any{"name": "private HTTP goal", "repo_path": "/private/source-preserved-path", "definition": GoalLoopDefinition{Title: "private", AcceptanceCriteria: []AcceptanceCriterion{{ID: "accept", Text: "inspect", Verify: "inspect private report", VerifyKind: "manual"}}}, "limits": DefaultGoalLoopLimits(), "config": config})
	must(t, e)
	return string(raw)
}
func goalHTTPRow(t *testing.T, w *httptest.ResponseRecorder) GoalLoop {
	t.Helper()
	scheduledStatus(t, w, 200)
	var row GoalLoop
	must(t, json.Unmarshal(w.Body.Bytes(), &row))
	return row
}

func TestGoalHTTPWorkspaceExemptCRUDOwnerAndAtomicSettings(t *testing.T) {
	f := goalHTTPSetup(t)
	base := "/api/v1/workspaces/ws/goal-loops"
	// This editor deliberately has no feature grants: source Goal Loops are
	// workspace-axis Exempt, not a new ScheduledTasks or fictitious Loops grant.
	row := goalHTTPRow(t, f.call(t, "denied", "POST", base, goalCreateBody(t, DefaultGoalLoopConfig())))
	if row.CreatedBy != f.base.users["denied"].ID {
		t.Fatal(row)
	}
	path := "/api/v1/goal-loops/" + row.ID
	scheduledStatus(t, f.call(t, "viewer", "GET", path, ""), 200)
	scheduledStatus(t, f.call(t, "outsider", "GET", path, ""), 403)
	changed := row.Config
	changed.AllowCommits = true
	raw, e := sourceJSON(map[string]any{"config": changed, "name": "must not land"})
	must(t, e)
	scheduledStatus(t, f.call(t, "bob", "PATCH", path, string(raw)), 403)
	unchanged, e := f.repo.Get(context.Background(), row.ID)
	must(t, e)
	if unchanged.Name != row.Name || unchanged.Config.AllowCommits {
		t.Fatal(unchanged)
	}
	// Unchanged full-form config is not an owner change.
	raw, e = sourceJSON(map[string]any{"config": row.Config, "name": "other editor rename"})
	must(t, e)
	renamed := goalHTTPRow(t, f.call(t, "bob", "PATCH", path, string(raw)))
	if renamed.Name != "other editor rename" {
		t.Fatal(renamed)
	}
	raw, e = sourceJSON(map[string]any{"config": changed})
	must(t, e)
	updated := goalHTTPRow(t, f.call(t, "admin", "PATCH", path, string(raw)))
	if !updated.Config.AllowCommits {
		t.Fatal(updated)
	}
	bad := updated.Config
	bad.Mode = "research"
	raw, e = sourceJSON(map[string]any{"name": "atomic rejection", "config": bad})
	must(t, e)
	scheduledStatus(t, f.call(t, "admin", "PATCH", path, string(raw)), 400)
	unchanged, e = f.repo.Get(context.Background(), row.ID)
	must(t, e)
	if unchanged.Name != renamed.Name {
		t.Fatal(unchanged)
	}
	scheduledStatus(t, f.call(t, "viewer", "DELETE", path, ""), 403)
	scheduledStatus(t, f.call(t, "admin", "DELETE", path, ""), 204)
	scheduledStatus(t, f.call(t, "admin", "GET", path, ""), 404)
}
func TestGoalHTTPResearchReservedCriterionSettingsAndExtraction(t *testing.T) {
	f := goalHTTPSetup(t)
	base := "/api/v1/workspaces/ws/goal-loops"
	config := DefaultGoalLoopConfig()
	config.Mode = "research"
	row := goalHTTPRow(t, f.call(t, "owner", "POST", base, goalCreateBody(t, config)))
	c := row.Definition.AcceptanceCriteria[len(row.Definition.AcceptanceCriteria)-1]
	if c.ID != "otto-research-report" || c.VerifyCmd == nil || *c.VerifyCmd != "test -s findings.md" {
		t.Fatal(c)
	}
	for _, body := range []string{`{}`, `{"name":null}`, `{"name":"a","name":"b"}`} {
		scheduledStatus(t, f.call(t, "outsider", "POST", base, body), 422)
	}
	scheduledStatus(t, f.call(t, "outsider", "POST", base, `{"name":`), 400)
	scheduledStatus(t, f.call(t, "owner", "POST", base, "null"), 422)
	path := "/api/v1/goal-loops/" + row.ID
	scheduledStatus(t, f.call(t, "outsider", "GET", path+"?summary=wat", ""), 400)
	scheduledStatus(t, f.call(t, "owner", "GET", path+"?summary=true&summary=false", ""), 400)
	scheduledStatus(t, f.call(t, "owner", "GET", path+"?unknown=%FF&summary=false", ""), 200)
	scheduledStatus(t, f.call(t, "owner", "GET", path+"/iterations/notnumber", ""), 400)
	scheduledStatus(t, f.call(t, "owner", "GET", path+"/iterations/4294967296", ""), 400)
	head := f.call(t, "owner", "HEAD", path, "")
	scheduledStatus(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Fatal(head)
	}
	scheduledStatus(t, f.call(t, "owner", "PUT", path, ""), 405)
	scheduledStatus(t, f.call(t, "owner", "GET", path+"/", ""), 404)
}
func TestGoalHTTPHumanIdentityEvidenceAndQuestionSerialization(t *testing.T) {
	f := goalHTTPSetup(t)
	ctx := context.Background()
	config := DefaultGoalLoopConfig()
	row := goalHTTPRow(t, f.call(t, "owner", "POST", "/api/v1/workspaces/ws/goal-loops", goalCreateBody(t, config)))
	criterion := AcceptanceCriterion{ID: "human", Text: "inspect", Verify: "inspect actual private evidence", VerifyKind: "human"}
	definition := row.Definition
	definition.AcceptanceCriteria = []AcceptanceCriterion{criterion}
	raw, e := sourceJSON(definition)
	must(t, e)
	_, e = f.repo.store.Writer.Exec(`UPDATE goal_loops SET definition_json=? WHERE id=?`, string(raw), row.ID)
	must(t, e)
	must(t, f.repo.UpdateRuntime(ctx, row.ID, GoalBlocked, PhaseDone, 0, 0))
	ledger := row.Ledger
	ledger.Questions = []GoalQuestion{{ID: "question", Question: "which approach?"}}
	ledger.RepeatedFailures = 2
	ledger.LastFailureSignature = "old"
	must(t, f.repo.SetLedger(ctx, row.ID, ledger))
	path := "/api/v1/goal-loops/" + row.ID
	// A real PAT plus trusted managed credential wrapper exercises the source
	// human check without creating or running a fake agent session.
	original := f.options.Resolve
	f.options.Resolve = func(r *http.Request) (auth.Context, error) {
		a, e := original(r)
		a.ManagedSessionID = pointer("private-managed")
		return a, e
	}
	f.h, e = NewGoalHTTP(f.options)
	must(t, e)
	w := f.call(t, "owner", "POST", path+"/criteria/human/verify", `{"evidence":"observed"}`)
	scheduledStatus(t, w, 403)
	if !strings.Contains(w.Body.String(), "a person must record") {
		t.Fatal(w.Body.String())
	}
	f.options.Resolve = original
	f.h, e = NewGoalHTTP(f.options)
	must(t, e)
	h := NewGoalControl()
	f.service.registry().replace(row.ID, h)
	scheduledStatus(t, f.call(t, "owner", "POST", path+"/criteria/human/verify", `{"evidence":"observed"}`), 409)
	f.service.registry().deregister(row.ID, h)
	verified := goalHTTPRow(t, f.call(t, "bob", "POST", path+"/criteria/human/verify", `{"evidence":"  observed private evidence  ","verified_by":"forged"}`))
	if len(verified.Ledger.Verifications) != 1 || verified.Ledger.Verifications[0].VerifiedBy != f.base.users["bob"].ID || verified.Ledger.Verifications[0].CriterionRevision != criterion.Revision() || verified.Ledger.Verifications[0].Evidence != "observed private evidence" {
		t.Fatal(verified.Ledger)
	}
	answered := goalHTTPRow(t, f.call(t, "owner", "POST", path+"/questions/question/answer", `{"answer":"  choose private path  "}`))
	if answered.Ledger.Questions[0].Answer == nil || *answered.Ledger.Questions[0].Answer != "choose private path" || answered.Ledger.RepeatedFailures != 0 || answered.Ledger.LastFailureSignature != "" {
		t.Fatal(answered.Ledger)
	}
	scheduledStatus(t, f.call(t, "owner", "POST", path+"/questions/question/answer", `{"answer":"second"}`), 404)
}
func TestGoalHTTPLifecycleBindingsAndBudgetFailBeforeAgent(t *testing.T) {
	f := goalHTTPSetup(t)
	row := goalHTTPRow(t, f.call(t, "owner", "POST", "/api/v1/workspaces/ws/goal-loops", goalCreateBody(t, DefaultGoalLoopConfig())))
	path := "/api/v1/goal-loops/" + row.ID
	scheduledStatus(t, f.call(t, "owner", "POST", path+"/pause", ""), 400)
	scheduledStatus(t, f.call(t, "owner", "POST", path+"/resume", ""), 400)
	scheduledStatus(t, f.call(t, "owner", "POST", path+"/iterations/1/agents/0/retry", ""), 400)
	// Malformed actual stored budget settings fail closed before worktree setup
	// or any managed definer/controller startup; no successful budget mock.
	_, e := f.repo.store.Writer.Exec(`INSERT INTO settings(key,value_json) VALUES('usage_budgets','{"enforce":"yes please"}')`)
	must(t, e)
	blocked := f.call(t, "owner", "POST", path+"/start", "")
	scheduledStatus(t, blocked, 400)
	if !strings.Contains(blocked.Body.String(), "Budget exceeded") || !strings.Contains(blocked.Body.String(), "Budget settings unavailable") {
		t.Fatal(blocked.Body.String())
	}
	scheduledStatus(t, f.call(t, "owner", "POST", "/api/v1/workspaces/ws/goal-loops/define", `{"seed":"private","repo_path":"/private"}`), 400)
	fresh, e := f.repo.Get(context.Background(), row.ID)
	must(t, e)
	if fresh.Status != GoalDraft || fresh.WorktreePath != nil || fresh.IterationsStarted != 0 {
		t.Fatal(fresh)
	}
	stopped := goalHTTPRow(t, f.call(t, "bob", "POST", path+"/stop", "not JSON and not needed"))
	if stopped.Status != GoalStopped {
		t.Fatal(stopped)
	}
	scheduledStatus(t, f.call(t, "owner", "POST", path+"/start", ""), 400)
	var sessions int
	must(t, f.repo.store.Reader.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions))
	if sessions != 0 {
		t.Fatal(sessions)
	}
}
func TestGoalHTTPConstructorRejectsMissingAndForeignDependencies(t *testing.T) {
	f := goalHTTPSetup(t)
	var typedNil *goalHTTPPolicy
	for _, which := range []string{"service", "budget", "policy", "typednil", "resolve", "uninitializedbudget"} {
		bad := f.options
		switch which {
		case "service":
			bad.Service = nil
		case "budget":
			bad.Budget = nil
		case "policy":
			bad.Policy = nil
		case "typednil":
			bad.Policy = typedNil
		case "resolve":
			bad.Resolve = nil
		case "uninitializedbudget":
			bad.Budget = &budget.Service{}
		}
		if _, e := NewGoalHTTP(bad); e == nil {
			t.Fatal(which)
		}
	}

	_, foreign := scheduledFixture(t)
	foreignBudget, e := budget.New(foreign, goalUnusedSpend{})
	must(t, e)
	bad := f.options
	bad.Budget = foreignBudget
	if _, e = NewGoalHTTP(bad); e == nil {
		t.Fatal("foreign-state budget accepted")
	}
}

func TestGoalHTTPSourceTuplePathDiagnosticsAndUsizeRange(t *testing.T) {
	f := goalHTTPSetup(t)
	for _, v := range []struct{ path, want string }{
		{"/api/v1/goal-loops/missing/iterations/notnumber", "Invalid URL: Cannot parse value at index 1 with value `notnumber` to a `u32`"},
		{"/api/v1/goal-loops/missing/iterations/1/agents/notnumber/retry", "Invalid URL: Cannot parse value at index 2 with value `notnumber` to a `usize`"},
	} {
		w := f.call(t, "owner", "GET", v.path, "")
		if strings.HasSuffix(v.path, "/retry") {
			w = f.call(t, "owner", "POST", v.path, "")
		}
		scheduledStatus(t, w, 400)
		if w.Body.String() != v.want {
			t.Fatalf("%q want %q", w.Body.String(), v.want)
		}
	}
}
func TestGoalHTTPCloseCancelsAdmittedSettingsWriteBeforeStateClose(t *testing.T) {
	f := goalHTTPSetup(t)
	row := goalHTTPRow(t, f.call(t, "owner", "POST", "/api/v1/workspaces/ws/goal-loops", goalCreateBody(t, DefaultGoalLoopConfig())))
	held, e := f.repo.store.Writer.Conn(context.Background())
	must(t, e)
	defer held.Close()
	heldSecond, e := f.repo.store.Writer.Conn(context.Background())
	must(t, e)
	defer heldSecond.Close()
	before := f.repo.store.Writer.Stats().WaitCount
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response <- f.call(t, "owner", "PATCH", "/api/v1/goal-loops/"+row.ID, `{"name":"must not commit"}`)
	}()
	deadline := time.Now().Add(time.Second)
	for f.repo.store.Writer.Stats().WaitCount == before && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f.repo.store.Writer.Stats().WaitCount == before {
		t.Fatal("request never reached owned writer admission")
	}
	closed := make(chan struct{})
	go func() { f.service.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(300 * time.Millisecond):
		t.Error("Close did not cancel admitted settings write")
	}
	// Always release this controlled private blocker so an observed failure can
	// clean up the real service and Store without abandoning accepted goroutines.
	must(t, held.Close())
	must(t, heldSecond.Close())
	select {
	case <-response:
	case <-time.After(time.Second):
		t.Fatal("HTTP request outlived lifecycle close")
	}
	<-closed
	fresh, e := f.repo.Get(context.Background(), row.ID)
	must(t, e)
	if fresh.Name != row.Name {
		t.Fatal("canceled write committed", fresh.Name)
	}
}

func TestGoalHTTPSourceHumanCredentialAndOverflowingPhaseLimits(t *testing.T) {
	for _, v := range []struct {
		managed *string
		mcp     bool
		denied  bool
	}{{pointer("author-session"), false, true}, {pointer("internal-session"), true, true}, {nil, true, true}, {nil, false, false}} {
		if (requireGoalHumanCredential(v.managed, v.mcp) != nil) != v.denied {
			t.Fatal(v)
		}
	}
	config, limits := DefaultGoalLoopConfig(), DefaultGoalLoopLimits()
	must(t, validateGoalSettings(config, limits))
	limits.PerPhaseTimeoutSecs = ^uint64(0)
	if validateGoalSettings(config, limits) == nil {
		t.Fatal("source Instant overflow accepted")
	}
	limits.PerPhaseTimeoutSecs = 86400
	must(t, validateGoalSettings(config, limits))
}
func TestGoalHTTPSourceSummaryOldBodiesAndIterationRecovery(t *testing.T) {
	f := goalHTTPSetup(t)
	row := goalHTTPRow(t, f.call(t, "owner", "POST", "/api/v1/workspaces/ws/goal-loops", goalCreateBody(t, DefaultGoalLoopConfig())))
	for i := uint32(1); i <= 2; i++ {
		it, e := f.repo.AddIteration(context.Background(), row.ID, row.WorkspaceID, i, "private context", row.Config.Executors)
		must(t, e)
		must(t, f.repo.SetIterPlan(context.Background(), it.ID, "private plan"))
		must(t, f.repo.SetIterContextOut(context.Background(), it.ID, "private digest"))
	}
	path := "/api/v1/goal-loops/" + row.ID
	w := f.call(t, "owner", "GET", path+"?summary=true", "")
	scheduledStatus(t, w, 200)
	var detail GoalLoopDetail
	must(t, json.Unmarshal(w.Body.Bytes(), &detail))
	if len(detail.Iterations) != 2 || detail.Iterations[0].Plan != "" || detail.Iterations[0].ContextIn != "" || detail.Iterations[0].ContextOut != "" || detail.Iterations[1].Plan != "private plan" {
		t.Fatal(detail.Iterations)
	}
	w = f.call(t, "owner", "GET", path+"/iterations/1", "")
	scheduledStatus(t, w, 200)
	var it GoalLoopIteration
	must(t, json.Unmarshal(w.Body.Bytes(), &it))
	if it.Plan != "private plan" || it.ContextIn != "private context" {
		t.Fatal(it)
	}
	h := f.call(t, "owner", "HEAD", path+"/iterations/1", "")
	scheduledStatus(t, h, 200)
	if h.Body.Len() != 0 || h.Header().Get("Content-Length") != w.Header().Get("Content-Length") {
		t.Fatal(h)
	}
}
func TestGoalHTTPExactSourceBindings(t *testing.T) {
	bindings := map[string][]string{
		"/api/v1/workspaces/ws/goal-loops":                  {"GET", "HEAD", "POST"},
		"/api/v1/workspaces/ws/goal-loops/define":           {"POST"},
		"/api/v1/goal-loops/id":                             {"GET", "HEAD", "PATCH", "DELETE"},
		"/api/v1/goal-loops/id/start":                       {"POST"},
		"/api/v1/goal-loops/id/pause":                       {"POST"},
		"/api/v1/goal-loops/id/resume":                      {"POST"},
		"/api/v1/goal-loops/id/stop":                        {"POST"},
		"/api/v1/goal-loops/id/criteria/c/verify":           {"POST"},
		"/api/v1/goal-loops/id/questions/q/answer":          {"POST"},
		"/api/v1/goal-loops/id/iterations/1/agents/0/retry": {"POST"},
		"/api/v1/goal-loops/id/iterations/1":                {"GET", "HEAD"},
	}
	explicit, heads := 0, 0
	for path, methods := range bindings {
		r := matchGoalRoute(path)
		if r.kind == "" || r.allow != strings.Join(methods, ",") {
			t.Fatal(path, r)
		}
		for _, m := range methods {
			if m == "HEAD" {
				heads++
			} else {
				explicit++
			}
		}
	}
	if len(bindings) != 11 || explicit != 14 || heads != 3 {
		t.Fatal(len(bindings), explicit, heads)
	}
}

func TestGoalHTTPSourceExhaustedResumeIsNoopDespiteRouteAllowance(t *testing.T) {
	f := goalHTTPSetup(t)
	config := DefaultGoalLoopConfig()
	config.Mode = "research"
	row := goalHTTPRow(t, f.call(t, "owner", "POST", "/api/v1/workspaces/ws/goal-loops", goalCreateBody(t, config)))
	must(t, f.repo.UpdateRuntime(context.Background(), row.ID, GoalExhausted, PhaseDone, 0, 0))
	got := goalHTTPRow(t, f.call(t, "owner", "POST", "/api/v1/goal-loops/"+row.ID+"/resume", ""))
	if got.Status != GoalExhausted || got.WorktreePath != nil || f.service.ActiveLoops() != 0 {
		t.Fatal("source terminal exhaustion was revived", got)
	}
}
