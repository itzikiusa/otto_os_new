package k8s

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/identity"
	"reflect"
	"strings"
	"testing"
	"time"
)

func actionNow() time.Time { return time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC) }
func actionReq(action, kind, name, params string) ActionRequest {
	return ActionRequest{Action: action, Kind: kind, NS: "shop", Name: name, Params: json.RawMessage(params)}
}
func actionPlan(t *testing.T, action, kind, name, params string) ActionPlan {
	t.Helper()
	p, e := PlanAction(actionReq(action, kind, name, params), actionNow(), ActionInputs{})
	if e != nil {
		t.Fatal(action, kind, e)
	}
	return p
}
func assertStep(t *testing.T, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
}
func patchBody(t *testing.T, step []string) map[string]any {
	t.Helper()
	var body map[string]any
	if e := json.Unmarshal([]byte(step[len(step)-1]), &body); e != nil {
		t.Fatal(e)
	}
	return body
}
func TestActionRestartScaleAndDeleteSourceCases(t *testing.T) {
	for _, kind := range []string{"deployments", "statefulsets", "daemonsets"} {
		p := actionPlan(t, "restart", kind, "web", `{}`)
		assertStep(t, p.Steps[0], []string{"rollout", "restart", kind + "/web", "-n", "shop"})
	}
	p := actionPlan(t, "restart", "rollouts", "checkout", `{}`)
	assertStep(t, p.Steps[0][:len(p.Steps[0])-1], []string{"patch", "rollouts.argoproj.io/checkout", "-n", "shop", "--type", "merge", "-p"})
	if patchBody(t, p.Steps[0])["spec"].(map[string]any)["restartAt"] != "2026-09-01T12:00:00Z" {
		t.Fatal(p)
	}
	assertStep(t, actionPlan(t, "scale", "deployments", "web", `{"replicas":3}`).Steps[0], []string{"scale", "deployments/web", "-n", "shop", "--replicas=3"})
	assertStep(t, actionPlan(t, "scale", "rollouts", "checkout", `{"replicas":"2"}`).Steps[0], []string{"scale", "rollouts.argoproj.io/checkout", "-n", "shop", "--replicas=2"})
	assertStep(t, actionPlan(t, "scale", "deployments", "web", `{"replicas":0,"confirm_name":"web"}`).Steps[0], []string{"scale", "deployments/web", "-n", "shop", "--replicas=0"})
	for _, tc := range []struct {
		params string
		extra  []string
	}{{`{"confirm_name":"p"}`, nil}, {`{"confirm_name":"p","grace":30}`, []string{"--grace-period=30"}}, {`{"confirm_name":"p","grace":0}`, []string{"--grace-period=0", "--force"}}} {
		assertStep(t, actionPlan(t, "delete_pod", "pods", "p", tc.params).Steps[0], append([]string{"delete", "pods/p", "-n", "shop"}, tc.extra...))
	}
	for _, r := range []ActionRequest{actionReq("restart", "pods", "p", `{}`), actionReq("scale", "daemonsets", "x", `{"replicas":1}`), actionReq("scale", "deployments", "web", `{}`), actionReq("scale", "deployments", "web", `{"replicas":0}`), actionReq("scale", "deployments", "web", `{"replicas":-1}`), actionReq("scale", "deployments", "web", `{"replicas":10001}`), actionReq("scale", "deployments", "web", `{"replicas":1.0}`), actionReq("delete_pod", "pods", "p", `{}`), actionReq("delete_pod", "pods", "p", `{"confirm_name":"other"}`), actionReq("delete_pod", "pods", "p", `{"confirm_name":"p","grace":-1}`), actionReq("delete_pod", "deployments", "p", `{"confirm_name":"p"}`)} {
		if _, e := PlanAction(r, actionNow(), ActionInputs{}); e == nil {
			t.Fatal(r)
		}
	}
}
func TestActionRolloutSourceCases(t *testing.T) {
	p := actionPlan(t, "rollout_status", "deployments", "web", `{}`)
	assertStep(t, p.Steps[0], []string{"rollout", "status", "deployments/web", "-n", "shop", "--timeout=5s"})
	if !p.TolerateNonzero {
		t.Fatal(p)
	}
	assertStep(t, actionPlan(t, "rollout_undo", "statefulsets", "db", `{"confirm_name":"db","to_revision":4}`).Steps[0], []string{"rollout", "undo", "statefulsets/db", "-n", "shop", "--to-revision=4"})
	for _, action := range []string{"rollout_pause", "rollout_resume"} {
		verb := strings.TrimPrefix(action, "rollout_")
		assertStep(t, actionPlan(t, action, "deployments", "web", `{}`).Steps[0], []string{"rollout", verb, "deployments/web", "-n", "shop"})
		body := patchBody(t, actionPlan(t, action, "rollouts", "checkout", `{}`).Steps[0])
		if body["spec"].(map[string]any)["paused"] != (verb == "pause") {
			t.Fatal(body)
		}
	}
	for _, params := range []string{`{}`, `{"full":true}`} {
		p = actionPlan(t, "rollout_promote", "rollouts", "checkout", params)
		want := 2
		if params != `{}` {
			want = 3
		}
		if len(p.Steps) != want {
			t.Fatal(p)
		}
		if !strings.Contains(strings.Join(p.Steps[0], " "), "--subresource=status") || patchBody(t, p.Steps[0])["status"].(map[string]any)["pauseConditions"] != nil {
			t.Fatal(p)
		}
		if want == 3 && patchBody(t, p.Steps[1])["status"].(map[string]any)["promoteFull"] != true {
			t.Fatal(p)
		}
		if patchBody(t, p.Steps[want-1])["spec"].(map[string]any)["paused"] != false {
			t.Fatal(p)
		}
	}
	for _, action := range []string{"rollout_abort", "rollout_retry"} {
		p = actionPlan(t, action, "rollouts", "checkout", `{}`)
		if !strings.Contains(strings.Join(p.Steps[0], " "), "--subresource=status") || patchBody(t, p.Steps[0])["status"].(map[string]any)["abort"] != (action == "rollout_abort") {
			t.Fatal(p)
		}
	}
	for _, r := range []ActionRequest{actionReq("rollout_undo", "deployments", "web", `{}`), actionReq("rollout_pause", "statefulsets", "db", `{}`), actionReq("rollout_abort", "deployments", "web", `{}`)} {
		if _, e := PlanAction(r, actionNow(), ActionInputs{}); e == nil {
			t.Fatal(r)
		}
	}
}
func TestActionArgoCDAndCronSourceCases(t *testing.T) {
	app := arrAt(fixtureJSON(t, "applications"), "/items")[0]
	inputs := ActionInputs{Application: &app}
	r := actionReq("argocd_sync", "applications", "shop-prod", `{}`)
	r.NS = "argocd"
	p, e := PlanAction(r, actionNow(), inputs)
	if e != nil {
		t.Fatal(e)
	}
	syncBody := patchBody(t, p.Steps[0])["operation"].(map[string]any)["sync"].(map[string]any)
	if syncBody["revision"] != "main" || syncBody["prune"] != false {
		t.Fatal(syncBody)
	}
	r.Params = json.RawMessage(`{"revision":"v1.2.3","prune":true}`)
	if _, e = PlanAction(r, actionNow(), inputs); e == nil {
		t.Fatal("prune without confirm")
	}
	r.Params = json.RawMessage(`{"revision":"v1.2.3","prune":true,"confirm_name":"shop-prod"}`)
	p, e = PlanAction(r, actionNow(), inputs)
	if e != nil {
		t.Fatal(e)
	}
	syncBody = patchBody(t, p.Steps[0])["operation"].(map[string]any)["sync"].(map[string]any)
	if syncBody["revision"] != "v1.2.3" || syncBody["prune"] != true {
		t.Fatal(syncBody)
	}
	if patchBody(t, actionPlan(t, "argocd_sync", "applications", "x", `{}`).Steps[0])["operation"].(map[string]any)["sync"].(map[string]any)["revision"] != "HEAD" {
		t.Fatal("default revision")
	}
	assertStep(t, actionPlan(t, "argocd_refresh", "applications", "shop-prod", `{}`).Steps[0], []string{"annotate", "applications.argoproj.io/shop-prod", "-n", "shop", "argocd.argoproj.io/refresh=normal", "--overwrite"})
	if actionPlan(t, "argocd_refresh", "applications", "shop-prod", `{"hard":true}`).Steps[0][4] != "argocd.argoproj.io/refresh=hard" {
		t.Fatal("hard refresh")
	}
	p = actionPlan(t, "argocd_terminate_op", "applications", "shop-prod", `{}`)
	assertStep(t, p.Steps[0], []string{"patch", "applications.argoproj.io/shop-prod", "-n", "shop", "--type", "json", "-p", `[{"op":"remove","path":"/operation"}]`})
	r = actionReq("argocd_app_restart", "applications", "shop-prod", `{}`)
	r.NS = "argocd"
	p, e = PlanAction(r, actionNow(), inputs)
	if e != nil || len(p.Steps) != 3 || p.Message != "restarted Deployment/web, Rollout/checkout, StatefulSet/redis" {
		t.Fatal(p, e)
	}
	assertStep(t, p.Steps[0], []string{"rollout", "restart", "deployments/web", "-n", "shop"})
	assertStep(t, p.Steps[2], []string{"rollout", "restart", "statefulsets/redis", "-n", "shop-data"})
	for _, kind := range []string{"Deployment", "rollouts"} {
		r.Params = json.RawMessage(`{"resource_kind":"` + kind + `"}`)
		p, e = PlanAction(r, actionNow(), inputs)
		if e != nil || len(p.Steps) != 1 {
			t.Fatal(p, e)
		}
	}
	r.Params = json.RawMessage(`{"resource_kind":"Job"}`)
	if _, e = PlanAction(r, actionNow(), inputs); e == nil {
		t.Fatal("unsupported app child")
	}
	assertStep(t, actionPlan(t, "cronjob_trigger", "cronjobs", "nightly", `{}`).Steps[0], []string{"create", "job", "--from=cronjob/nightly", "nightly-manual-1788264000", "-n", "shop"})
	for _, action := range []string{"cronjob_suspend", "cronjob_resume"} {
		p = actionPlan(t, action, "cronjobs", "nightly", `{}`)
		if patchBody(t, p.Steps[0])["spec"].(map[string]any)["suspend"] != (action == "cronjob_suspend") {
			t.Fatal(p)
		}
	}
	if n := ManualJobName(strings.Repeat("a", 80), actionNow()); len(n) > 63 || !strings.HasSuffix(n, "-manual-1788264000") {
		t.Fatal(n)
	}
	if !NeedsApplication("argocd_app_restart") || !NeedsApplication("argocd_sync") || NeedsApplication("restart") {
		t.Fatal("application read boundary")
	}
}
func TestActionMalformedAndConfirmationRetainRawName(t *testing.T) {
	for _, r := range []ActionRequest{actionReq("explode", "pods", "p", `{}`), actionReq("restart", "widgets", "p", `{}`), actionReq("restart", "deployments", "--bad", `{}`), actionReq("restart", "deployments", "a b", `{}`), {Action: "restart", Kind: "deployments", Name: "web"}, actionReq("cronjob_trigger", "jobs", "j", `{}`), actionReq("argocd_refresh", "deployments", "web", `{}`)} {
		if _, e := PlanAction(r, actionNow(), ActionInputs{}); e == nil {
			t.Fatal(r)
		}
	}
	r := actionReq("restart", "deployments", "web", "")
	if _, e := PlanAction(r, actionNow(), ActionInputs{}); e != nil {
		t.Fatal(e)
	}
	r = actionReq("scale", "deployments", " web ", `{"replicas":0,"confirm_name":"web"}`)
	if _, e := PlanAction(r, actionNow(), ActionInputs{}); e == nil {
		t.Fatal("source compares confirmation with raw request name")
	}
}
func TestActionExecutionRechecksBeforeEachStepAndToleratesOnlyNonAuth(t *testing.T) {
	k := NewKubectl("private-kubectl", Cluster{}, nil)
	calls, checks := 0, 0
	k.Executor = executorFunc(func(_ context.Context, inv Invocation) (CLIOutput, error) {
		calls++
		return CLIOutput{Stdout: " done \n"}, nil
	})
	guard := func(context.Context, ActionRequest) error {
		checks++
		if checks == 3 {
			return core.Error{Kind: core.Forbidden, Detail: "revoked"}
		}
		return nil
	}
	_, e := executeAction(context.Background(), k, actionReq("rollout_promote", "rollouts", "checkout", `{"full":true}`), guard)
	errorKind(t, e, core.Forbidden)
	if calls != 1 || checks != 3 {
		t.Fatal(calls, checks)
	}
	k.Executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) {
		return CLIOutput{Status: 1, Stdout: "Waiting ", Stderr: " token=AKIAIOSFODNN7EXAMPLE "}, nil
	})
	response, e := ExecuteAction(context.Background(), k, actionReq("rollout_status", "deployments", "web", `{}`))
	if e != nil || response.OK || !strings.HasSuffix(response.Message, " — not complete") || response.Output == nil || strings.Contains(*response.Output, "AKIAIOSFODNN7EXAMPLE") {
		t.Fatal(response, e)
	}
	k.Executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) {
		return CLIOutput{Status: 1, Stderr: "Error from server (Forbidden): no"}, nil
	})
	_, e = ExecuteAction(context.Background(), k, actionReq("rollout_status", "deployments", "web", `{}`))
	errorKind(t, e, core.Forbidden)
}

func TestActionFetchedNullApplicationIsPresentNotMissing(t *testing.T) {
	k := NewKubectl("private-kubectl", Cluster{}, nil)
	k.Executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) { return CLIOutput{Stdout: "null"}, nil })
	_, e := ExecuteAction(context.Background(), k, actionReq("argocd_app_restart", "applications", "app", `{}`))
	errorKind(t, e, core.Invalid)
}

func TestActionConfirmationMessageUsesSourceLiteralName(t *testing.T) {
	_, e := PlanAction(actionReq("scale", "deployments", `a"b`, `{"replicas":0}`), actionNow(), ActionInputs{})
	if e == nil || e.Error() != `invalid: confirmation required: scaling to 0 stops every pod — set params.confirm_name to "a"b"` {
		t.Fatal(e)
	}
}

func TestActionAuthorizedUsesRealScopesAndRechecksRevokedGrant(t *testing.T) {
	ctx := context.Background()
	store := clusterStore(t)
	user, e := identity.New(store).Create(ctx, "action-user", "hash", "Actions", false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = NewClustersRepo(store).Create(ctx, newCluster("c", Imported)); e != nil {
		t.Fatal(e)
	}
	grants := access.NewGrantsRepo(store)
	if e = grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	security := NewAccess(store)
	if e = security.Initialize(ctx, user, "c"); e != nil {
		t.Fatal(e)
	}
	policies := access.NewResourceAccessRepo(store)
	policy, e := policies.GetPolicy(ctx, access.K8sCluster, "c")
	if e != nil {
		t.Fatal(e)
	}
	children := []string{"namespace:shop"}
	policy.Rules = []access.AccessRule{{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: user.ID, Effect: access.Allow, Operations: []string{"discover"}}, {ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: user.ID, Effect: access.Allow, Operations: []string{"apply", "restart"}, Children: &children}}
	if _, e = policies.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: user.ID}); e != nil {
		t.Fatal(e)
	}
	calls := 0
	k := NewKubectl("private-kubectl", Cluster{}, nil)
	k.Executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) { calls++; return CLIOutput{Stdout: "done"}, nil })
	if _, e = ExecuteActionAuthorized(ctx, k, actionReq("restart", "deployments", "web", `{}`), security, user, "c"); e != nil || calls != 1 {
		t.Fatal(e, calls)
	}
	// Every Argo CD action can fan out; namespace-only apply never authorizes it.
	_, e = ExecuteActionAuthorized(ctx, k, actionReq("argocd_refresh", "applications", "app", `{}`), security, user, "c")
	errorKind(t, e, core.Forbidden)
	if calls != 1 {
		t.Fatal("denied command ran")
	}
	calls = 0
	k.Executor = executorFunc(func(context.Context, Invocation) (CLIOutput, error) {
		calls++
		if e := grants.SetGrants(ctx, user.ID, nil); e != nil {
			t.Fatal(e)
		}
		return CLIOutput{Stdout: "first"}, nil
	})
	_, e = ExecuteActionAuthorized(ctx, k, actionReq("rollout_promote", "rollouts", "checkout", `{"full":true}`), security, user, "c")
	errorKind(t, e, core.NotFound)
	if calls != 1 {
		t.Fatal("revoked multi-step action continued", calls)
	}
}
