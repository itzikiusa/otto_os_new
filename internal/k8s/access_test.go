package k8s

import (
	"context"
	"reflect"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
)

func TestKubernetesNamespacePolicyAndLoadedEvaluator(t *testing.T) {
	u := identity.User{ID: "u1"}
	children := []string{"namespace:shop"}
	p := access.AccessPolicy{Kind: access.K8sCluster, ResourceID: "cluster-1", Mode: access.Enforced, Revision: 1, Rules: []access.AccessRule{{ID: "r1", SubjectKind: access.SubjectUser, SubjectID: u.ID, Effect: access.Allow, Operations: []string{"discover", "logs"}, Children: &children}}}
	names := []string{"shop", "payments", "Bad_Name"}
	want := []bool{true, false, false}
	if got := namespacesAllowingAnyIn(u, nil, p, "cluster-1", []string{"logs", "exec"}, names); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	u.IsRoot = true
	if got := namespacesAllowingAnyIn(u, nil, p, "cluster-1", []string{"exec"}, names); !reflect.DeepEqual(got, []bool{true, true, false}) {
		t.Fatal(got)
	}
	if e := ValidateClusterPolicy(p); e != nil {
		t.Fatal(e)
	}
	p.Rules[0].Operations = append(p.Rules[0].Operations, "k9s")
	errorKind(t, ValidateClusterPolicy(p), core.Invalid)
	for _, ns := range []string{"Bad_Name", "-shop", "shop-", "shop/name"} {
		if _, e := NamespaceScope(&ns); e == nil {
			t.Fatal(ns)
		}
	}
	if scope, e := NamespaceScope(ptr(" shop ")); e != nil || scope == nil || *scope != "namespace:shop" {
		t.Fatal(scope, e)
	}
	for action, want := range map[string]string{"restart": "restart", "scale": "scale", "delete_pod": "delete", "rollout_status": "workloads_view", "rollout_undo": "apply", "cronjob_trigger": "apply", "argocd_sync": "apply"} {
		got, e := ActionOperation(action)
		if e != nil || got != want {
			t.Fatal(action, got, e)
		}
	}
	if _, e := ActionOperation("unknown"); e == nil {
		t.Fatal("unknown action accepted")
	}
}
func TestKubernetesAccessOwnerCeilingK9sAndNativeAuthority(t *testing.T) {
	ctx := context.Background()
	store := clusterStore(t)
	user, e := identity.New(store).Create(ctx, "k8s-user", "hash", "Kubernetes User", false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = NewClustersRepo(store).Create(ctx, newCluster("c1", Kubeconfig)); e != nil {
		t.Fatal(e)
	}
	security := NewAccess(store)
	if ok, e := security.Allowed(ctx, user, "c1", "discover", nil); e != nil || ok {
		t.Fatal(ok, e)
	}
	errorKind(t, security.Check(ctx, user, "c1", "logs", nil), core.NotFound)
	if e = access.NewGrantsRepo(store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	if e = security.Initialize(ctx, user, "c1"); e != nil {
		t.Fatal(e)
	}
	if e = security.Check(ctx, user, "c1", "logs", ptr("shop")); e != nil {
		t.Fatal(e)
	}
	errorKind(t, security.Check(ctx, user, "c1", "exec", ptr("shop")), core.Forbidden)
	loaded, e := security.LoadEvaluator(ctx, user)
	if e != nil {
		t.Fatal(e)
	}
	policy, e := loaded.Policy(ctx, "c1")
	if e != nil || policy == nil || !loaded.Allows(*policy, "c1", "logs", ptr("shop")) {
		t.Fatal(policy, e)
	}
	policy.Rules[0].Operations = access.OperationsFor(access.K8sCluster)
	policy.Rules = append(policy.Rules, access.AccessRule{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: user.ID, Effect: access.Deny, Operations: []string{"logs"}})
	if _, e = access.NewResourceAccessRepo(store).PutPolicy(ctx, *policy, policy.Revision, access.AccessActor{RealUserID: user.ID}); e != nil {
		t.Fatal(e)
	}
	errorKind(t, security.CheckK9s(ctx, user, "c1"), core.Forbidden)
	errorKind(t, RequireSetupAuthority(ctx, user), core.Forbidden)
	root := user
	root.IsRoot = true
	if e = RequireSetupAuthority(ctx, root); e != nil {
		t.Fatal(e)
	}
	agent := auth.WithRequestCredential(ctx, auth.RequestCredential{Agent: true, RootWithheld: true})
	errorKind(t, RequireSetupAuthority(agent, root), core.Forbidden)
	root.Disabled = true
	errorKind(t, RequireSetupAuthority(ctx, root), core.Forbidden)
}
