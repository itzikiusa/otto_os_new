package monitor

import (
	"context"
	"otto/internal/identity"
	"otto/internal/k8s"
	"otto/internal/state"
)

type NSScopeKind = k8s.NSScopeKind
type NSScope = k8s.NSScope

const (
	NSAll  = k8s.NSAll
	NSOnly = k8s.NSOnly
)

func MetricsScopeFor(ctx context.Context, store *state.Store, user identity.User, id string) (*NSScope, error) {
	return k8s.MetricsScopeFor(ctx, store, user, id)
}

func MetricsScopeWith(ctx context.Context, ev *k8s.Evaluator, id string) (*NSScope, error) {
	return k8s.MetricsScopeWith(ctx, ev, id)
}

func RequireMetrics(ctx context.Context, store *state.Store, user identity.User, id string, ns *string) (NSScope, error) {
	return k8s.RequireMetrics(ctx, store, user, id, ns)
}

func RequireConfigure(ctx context.Context, store *state.Store, user identity.User, id string) error {
	return k8s.RequireConfigure(ctx, store, user, id)
}
