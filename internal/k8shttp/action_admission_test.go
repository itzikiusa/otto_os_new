package k8shttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/k8s"
	"slices"
	"testing"
)

func TestColdActionDenialSkipsKubectlResolution(t *testing.T) {
	ctx := context.Background()
	configArgs := []string{"config", "view", "--minify", "--flatten", "--raw", "-o", "json", "--context", "beta"}
	var attempted [][]string
	f := registry(t, fixtureExecutor(func(_ context.Context, i k8s.Invocation) (k8s.CLIOutput, error) {
		attempted = append(attempted, slices.Clone(i.Args))
		if slices.Equal(i.Args, configArgs) {
			return k8s.CLIOutput{Stdout: `{"current-context":"beta","clusters":[],"contexts":[],"users":[]}`}, nil
		}
		return k8s.CLIOutput{Stdout: "scaled"}, nil
	}))
	w := f.req("POST", "clusters", `{"name":"saved rollout","context_name":"beta"}`)
	if w.Code != http.StatusCreated {
		t.Fatal(w.Code, w.Body.String())
	}
	var cluster k8s.Cluster
	if err := json.Unmarshal(w.Body.Bytes(), &cluster); err != nil {
		t.Fatal(err)
	}
	member, err := identity.New(f.store).Create(ctx, "scope-action-member", "hash", "Rollout operator", false)
	if err != nil {
		t.Fatal(err)
	}
	grants := access.NewGrantsRepo(f.store)
	if err := grants.SetGrants(ctx, member.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	policies := access.NewResourceAccessRepo(f.store)
	policy, err := policies.GetPolicy(ctx, access.K8sCluster, cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	namespaces := []string{"namespace:shop"}
	policy.Rules = append(policy.Rules,
		access.AccessRule{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: member.ID, Effect: access.Allow, Operations: []string{"discover"}},
		access.AccessRule{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: member.ID, Effect: access.Allow, Operations: []string{"scale"}, Children: &namespaces},
	)
	if _, err := policies.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: f.a.EffectiveUser.ID}); err != nil {
		t.Fatal(err)
	}
	f.a = auth.Context{RealUser: member, EffectiveUser: member}
	f.h, err = NewActions(ActionsOptions{RegistryOptions: RegistryOptions{Options: Options{
		Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil },
		Policy:  NewPolicy(f.store, func(*http.Request, auth.Context, string) error { return nil }),
	}, Store: f.store, Clusters: f.srv}, Lists: k8s.NewListCache()})
	if err != nil {
		t.Fatal(err)
	}

	route := "clusters/" + cluster.ID + "/actions"
	w = f.req("POST", route, `{"action":"scale","kind":"rollouts","ns":"other","name":"checkout","params":{"replicas":2}}`)
	if w.Code != http.StatusForbidden || len(attempted) != 0 {
		t.Fatalf("denial must precede kubectl resolution: status %d, got %d attempts", w.Code, len(attempted))
	}
	w = f.req("POST", route, `{"action":"scale","kind":"rollouts","ns":"shop","name":"checkout","params":{"replicas":2}}`)
	want := []string{"--context", "beta", "--request-timeout", "20s", "scale", "rollouts.argoproj.io/checkout", "-n", "shop", "--replicas=2"}
	if w.Code != http.StatusOK || len(attempted) != 2 || !slices.Equal(attempted[0], configArgs) || !slices.Equal(attempted[1], want) {
		t.Fatalf("authorized scale did not use the saved context: status %d, got %v", w.Code, attempted)
	}
}
