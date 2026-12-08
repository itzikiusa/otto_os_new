package k8shttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/k8s"
	"slices"
	"strings"
	"testing"
)

func TestActionHTTPConfirmationAfterScopeBeforeColdPreparation(t *testing.T) {
	ctx := context.Background()
	var attempts [][]string
	configView := []string{"config", "view", "--minify", "--flatten", "--raw", "-o", "json", "--context", "fixture-context"}
	base := []string{"--context", "fixture-context", "--request-timeout", "20s"}
	command := func(args ...string) []string { return append(slices.Clone(base), args...) }
	scale := command("scale", "deployments/fixture-web", "-n", "fixture", "--replicas=2")
	scaleZero := command("scale", "deployments/fixture-web", "-n", "fixture", "--replicas=0")
	status := command("rollout", "status", "deployments/fixture-web", "-n", "fixture", "--timeout=5s")
	softRefresh := command("annotate", "applications.argoproj.io/fixture-web", "-n", "fixture", "argocd.argoproj.io/refresh=normal", "--overwrite")
	f := registry(t, fixtureExecutor(func(_ context.Context, invocation k8s.Invocation) (k8s.CLIOutput, error) {
		args := invocation.Args
		attempts = append(attempts, slices.Clone(args))
		if slices.Equal(args, configView) {
			return k8s.CLIOutput{Stdout: `{"current-context":"fixture-context","clusters":[],"contexts":[],"users":[]}`}, nil
		}
		for _, allowed := range [][]string{scale, scaleZero, status, softRefresh} {
			if slices.Equal(args, allowed) {
				return k8s.CLIOutput{Stdout: "recorded fixture action"}, nil
			}
		}
		return k8s.CLIOutput{}, errors.New("unexpected closed-recorder invocation")
	}))

	owner := f.a.EffectiveUser.ID
	create := func(environment string) k8s.Cluster {
		t.Helper()
		body := `{"name":"fixture-` + environment + `","context_name":"fixture-context","environment":"` + environment + `"}`
		w := f.req(http.MethodPost, "clusters", body)
		var cluster k8s.Cluster
		if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &cluster) != nil ||
			cluster.ID == "" || string(cluster.Environment) != environment || cluster.KubeconfigPath != nil {
			t.Fatalf("pathless registered fixture cluster not created: %d %s", w.Code, w.Body)
		}
		return cluster
	}
	prod, staging := create("prod"), create("staging")
	if len(attempts) != 0 {
		t.Fatal("cluster registration must remain cold")
	}
	member, err := identity.New(f.store).Create(ctx, "fixture-operator", "hash", "Fixture operator", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, member.ID, []access.Grant{
		{Feature: access.Kubernetes, Capability: access.View},
	}); err != nil {
		t.Fatal(err)
	}
	policies := access.NewResourceAccessRepo(f.store)
	namespaces := []string{"namespace:fixture"}
	rule := func(ops []string, scope *[]string) access.AccessRule {
		return access.AccessRule{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: member.ID,
			Effect: access.Allow, Operations: ops, Children: scope}
	}
	for _, c := range []k8s.Cluster{prod, staging} {
		policy, err := policies.GetPolicy(ctx, access.K8sCluster, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		policy.Rules = append(policy.Rules, rule([]string{"discover", "apply"}, nil),
			rule([]string{"scale", "workloads_view"}, &namespaces))
		if _, err := policies.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: owner}); err != nil {
			t.Fatal(err)
		}
	}
	f.h, err = NewActions(ActionsOptions{RegistryOptions: RegistryOptions{Options: Options{
		Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil },
		Policy:  NewPolicy(f.store, func(*http.Request, auth.Context, string) error { return nil }),
	}, Store: f.store, Clusters: f.srv}, Lists: k8s.NewListCache()})
	if err != nil {
		t.Fatal(err)
	}

	const prodError = "confirmation required: this is a production cluster"
	const agentError = "an agent session's credential cannot confirm a change to a cluster"
	type scenario struct {
		name, verb, kind, ns, params string
		cluster                    k8s.Cluster
		agent                      bool
		status                     int
		detail                     string
		calls                      [][]string
	}
	cases := []scenario{
		{name: "namespace-acl-precedes-confirmation", verb: "scale", kind: "deployments", ns: "outside",
			params: `{"replicas":2}`, cluster: prod, status: 403, detail: "cluster does not allow scale for this namespace"},
		{name: "prod-person-missing-confirmation", verb: "scale", params: `{"replicas":2}`,
			cluster: prod, status: 400, detail: prodError},
		{name: "prod-person-wrong-confirmation", verb: "scale", params: `{"replicas":2,"confirm_name":"fixture-other"}`,
			cluster: prod, status: 400, detail: prodError},
		{name: "prod-confirmation-must-be-typed", verb: "scale", params: `{"replicas":2,"confirm_name":true}`,
			cluster: prod, status: 400, detail: prodError},
		{name: "prod-agent-missing-confirmation", verb: "scale", params: `{"replicas":2}`,
			cluster: prod, agent: true, status: 400, detail: prodError},
		{name: "prod-agent-cannot-assert-confirmation", verb: "scale", params: `{"replicas":2,"confirm_name":"fixture-web"}`,
			cluster: prod, agent: true, status: 403, detail: agentError},
		{name: "staging-agent-cannot-assert-confirmation", verb: "scale", params: `{"replicas":2,"confirm_name":"fixture-web"}`,
			cluster: staging, agent: true, status: 403, detail: agentError},
		{name: "hard-argo-refresh-is-a-prod-mutation", verb: "argocd_refresh", kind: "applications", params: `{"hard":"yes"}`,
			cluster: prod, status: 400, detail: prodError},
		{name: "agent-confirmation-refused-even-on-status", verb: "rollout_status", params: `{"confirm_name":"fixture-web"}`,
			cluster: prod, agent: true, status: 403, detail: agentError},
		{name: "prod-person-typed-confirmation", verb: "scale", params: `{"replicas":2,"confirm_name":" fixture-web "}`,
			cluster: prod, status: 200, calls: [][]string{configView, scale}},
		{name: "prod-status-no-confirmation", verb: "rollout_status", cluster: prod, agent: true, status: 200, calls: [][]string{status}},
		{name: "prod-soft-argo-no-confirmation", verb: "argocd_refresh", kind: "applications",
			params: `{"hard":false}`, cluster: prod, status: 200, calls: [][]string{softRefresh}},
		{name: "staging-unconfirmed-nonzero-scale", verb: "scale", params: `{"replicas":2}`,
			cluster: staging, agent: true, status: 200, calls: [][]string{configView, scale}},
		// The existing per-verb planner retains its own validation on this
		// warmed fixture. The cold preparation oracle above is for the new gate.
		{name: "staging-zero-scale-still-needs-verb-confirmation", verb: "scale", params: `{"replicas":0}`,
			cluster: staging, status: 400, detail: "confirmation required: scaling to 0 stops every pod"},
		{name: "staging-zero-scale-with-verb-confirmation", verb: "scale", params: `{"replicas":0,"confirm_name":"fixture-web"}`,
			cluster: staging, status: 200, calls: [][]string{scaleZero}},
	}
	for _, tc := range cases {
		if !t.Run(tc.name, func(t *testing.T) {
			f.a = auth.Context{RealUser: member, EffectiveUser: member}
			if tc.agent {
				session := "fixture-managed-session"
				f.a.ManagedSessionID = &session
			}
			kind, ns := tc.kind, tc.ns
			if kind == "" {
				kind = "deployments"
			}
			if ns == "" {
				ns = "fixture"
			}
			body := `{"action":"` + tc.verb + `","kind":"` + kind + `","ns":"` + ns + `","name":"fixture-web"`
			if tc.params != "" {
				body += `,"params":` + tc.params
			}
			body += "}"
			previous := len(attempts)
			key := "k8s.action." + tc.verb
			var before int
			if err := f.store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE user_id=? AND action=? AND target=?`,
				member.ID, key, tc.cluster.ID).Scan(&before); err != nil {
				t.Fatal(err)
			}
			w := f.req(http.MethodPost, "clusters/"+tc.cluster.ID+"/actions", body)
			delta := attempts[previous:]
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.detail) || !slices.EqualFunc(delta, tc.calls, slices.Equal[[]string, string]) {
				t.Fatalf("status=%d body=%s recorder=%v, want status=%d detail=%q recorder=%v", w.Code, w.Body, delta, tc.status, tc.detail, tc.calls)
			}
			var after int
			if err := f.store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE user_id=? AND action=? AND target=?`,
				member.ID, key, tc.cluster.ID).Scan(&after); err != nil || after != before+1 {
				t.Fatalf("action audit row count %d -> %d, err=%v", before, after, err)
			}
			var raw string
			if err := f.store.Reader.QueryRowContext(ctx, `SELECT detail FROM audit_log WHERE user_id=? AND action=? AND target=? ORDER BY rowid DESC LIMIT 1`,
				member.ID, key, tc.cluster.ID).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var audit struct {
				OK          *bool   `json:"ok"`
				Error       *string `json:"error"`
				Environment string  `json:"environment"`
				Namespace   string  `json:"ns"`
				Name        string  `json:"name"`
			}
			if err := json.Unmarshal([]byte(raw), &audit); err != nil || audit.OK == nil ||
				*audit.OK != (tc.status == 200) || audit.Environment != string(tc.cluster.Environment) ||
				audit.Namespace != ns || audit.Name != "fixture-web" {
				t.Fatalf("unexpected scoped audit result: %s", raw)
			}
			if tc.status == 200 && audit.Error != nil ||
				tc.status != 200 && (audit.Error == nil || !strings.Contains(*audit.Error, tc.detail)) {
				t.Fatalf("unexpected outcome in scoped audit: %s", raw)
			}
		}) {
			return
		}
	}
}
