package monitor

import (
	"context"
	"errors"
	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/k8s"
	"reflect"
	"testing"
)

func TestSourceMonitorMetricsScopeUsesActualTierAndNamespacePolicy(t *testing.T) {
	c, _, _, _, _ := cycleFixture(t)
	ctx := context.Background()
	user, e := identity.New(c.store).Create(ctx, "metric-user", "hash", "Metrics User", false)
	if e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"c1", "c2"} {
		if _, e = k8s.NewClustersRepo(c.store).Create(ctx, k8s.NewCluster{ID: id, Name: id, Source: k8s.Imported, ContextName: "ctx"}); e != nil {
			t.Fatal(e)
		}
	}
	if scope, e := MetricsScopeFor(ctx, c.store, user, "c1"); e != nil || scope != nil {
		t.Fatal(scope, e)
	}
	if e = access.NewGrantsRepo(c.store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	resource := access.NewResourceAccessRepo(c.store)
	policy, e := resource.GetLivePolicy(ctx, access.K8sCluster, "c1")
	if e != nil {
		t.Fatal(e)
	}
	allowed := []string{"namespace:shop", "namespace:payments"}
	denied := []string{"namespace:payments"}
	policy.Mode = access.Enforced
	policy.Rules = []access.AccessRule{{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: user.ID, Effect: access.Allow, Operations: []string{"discover", "metrics"}, Children: &allowed}, {ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: user.ID, Effect: access.Deny, Operations: []string{"metrics"}, Children: &denied}}
	if _, e = resource.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: user.ID}); e != nil {
		t.Fatal(e)
	}
	scope, e := MetricsScopeFor(ctx, c.store, user, "c1")
	if e != nil || scope == nil || scope.Kind != NSOnly || !reflect.DeepEqual(scope.Namespaces, []string{"shop"}) || !scope.Allows("shop") || scope.Allows("payments") {
		t.Fatal(scope, e)
	}
	if _, e = RequireMetrics(ctx, c.store, user, "c1", ptr(" shop ")); e != nil {
		t.Fatal(e)
	}
	if _, e = RequireMetrics(ctx, c.store, user, "c1", ptr("payments")); errorKindOf(e) != core.Forbidden {
		t.Fatal(e)
	}
	if _, e = RequireMetrics(ctx, c.store, user, "c1", ptr("Bad_Name")); errorKindOf(e) != core.Invalid {
		t.Fatal(e)
	}
	root := user
	root.IsRoot = true
	scope, e = MetricsScopeFor(ctx, c.store, root, "c1")
	if e != nil || scope == nil || scope.Kind != NSAll || scope.NamespaceList() != nil {
		t.Fatal(scope, e)
	}
	disabled := root
	disabled.Disabled = true
	if scope, e = MetricsScopeFor(ctx, c.store, disabled, "c1"); e != nil || scope != nil {
		t.Fatal(scope, e)
	}
}
func errorKindOf(e error) core.Kind {
	var ce core.Error
	if errors.As(e, &ce) {
		return ce.Kind
	}
	return core.Internal
}
