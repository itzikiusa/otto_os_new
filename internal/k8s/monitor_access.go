package k8s

// Source: monitor/http.rs metrics_scope/require_metrics/configure. Candidate
// namespaces come from actual policy selections, never cluster discovery.
import (
	"context"
	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
	"slices"
	"strings"
)

type NSScopeKind uint8

const (
	NSAll NSScopeKind = iota
	NSOnly
)

type NSScope struct {
	Kind       NSScopeKind
	Namespaces []string
}

func (s NSScope) Allows(ns string) bool { return s.Kind == NSAll || slices.Contains(s.Namespaces, ns) }
func (s NSScope) NamespaceList() *[]string {
	if s.Kind == NSAll {
		return nil
	}
	out := append([]string{}, s.Namespaces...)
	return &out
}
func MetricsScopeFor(ctx context.Context, store *state.Store, user identity.User, id string) (*NSScope, error) {
	ev, e := NewAccess(store).LoadEvaluator(ctx, user)
	if e != nil {
		return nil, e
	}
	return MetricsScopeWith(ctx, ev, id)
}
func MetricsScopeWith(ctx context.Context, ev *Evaluator, id string) (*NSScope, error) {
	policy, e := ev.Policy(ctx, id)
	if e != nil || policy == nil {
		return nil, e
	}
	return metricsScopeIn(ev, *policy, id), nil
}
func metricsScopeIn(ev *Evaluator, policy access.AccessPolicy, id string) *NSScope {
	if !ev.Allows(policy, id, "discover", nil) {
		return nil
	}
	if ev.Allows(policy, id, "metrics", nil) {
		return &NSScope{Kind: NSAll}
	}
	granted := map[string]bool{}
	for _, rule := range policy.Rules {
		if rule.Children == nil {
			continue
		}
		for _, child := range *rule.Children {
			if ns, ok := strings.CutPrefix(child, "namespace:"); ok && ev.Allows(policy, id, "metrics", &ns) {
				granted[ns] = true
			}
		}
	}
	return &NSScope{Kind: NSOnly, Namespaces: sortedKeys(granted)}
}
func RequireMetrics(ctx context.Context, store *state.Store, user identity.User, id string, ns *string) (NSScope, error) {
	var namespace *string
	if ns != nil {
		if s := strings.TrimSpace(*ns); s != "" {
			namespace = &s
		}
	}
	if _, e := NamespaceScope(namespace); e != nil {
		return NSScope{}, e
	}
	scope, e := MetricsScopeFor(ctx, store, user, id)
	if e != nil {
		return NSScope{}, e
	}
	if scope == nil {
		return NSScope{}, core.Error{Kind: core.NotFound, Detail: "Kubernetes cluster"}
	}
	allowed := scope.Kind == NSAll || len(scope.Namespaces) > 0
	if namespace != nil {
		allowed = scope.Allows(*namespace)
	}
	if !allowed {
		return NSScope{}, core.Error{Kind: core.Forbidden, Detail: "cluster does not allow metrics for this namespace"}
	}
	return *scope, nil
}
func RequireConfigure(ctx context.Context, store *state.Store, user identity.User, id string) error {
	security := NewAccess(store)
	if e := security.Check(ctx, user, id, "configure", nil); e != nil {
		return e
	}
	ok, e := security.CanConfigure(ctx, user, id)
	if e != nil {
		return e
	}
	if !ok {
		return core.Error{Kind: core.Forbidden, Detail: "cluster does not allow configure"}
	}
	return nil
}
