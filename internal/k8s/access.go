package k8s

import (
	"context"
	"errors"
	"strings"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
)

func NamespaceScope(ns *string) (*string, error) {
	if ns == nil || trim(*ns) == "" {
		return nil, nil
	}
	name := trim(*ns)
	valid := len(name) <= 63 && !strings.HasPrefix(name, "-") && !strings.HasSuffix(name, "-")
	for _, b := range []byte(name) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-') {
			valid = false
		}
	}
	if !valid {
		return nil, core.Error{Kind: core.Invalid, Detail: "invalid Kubernetes namespace"}
	}
	return optional("namespace:" + name), nil
}
func ValidateClusterPolicy(policy access.AccessPolicy) error {
	if e := access.ValidatePolicy(policy); e != nil {
		return e
	}
	for _, rule := range policy.Rules {
		if rule.Children == nil {
			continue
		}
		for _, child := range *rule.Children {
			ns, ok := strings.CutPrefix(child, "namespace:")
			if !ok {
				return core.Error{Kind: core.Invalid, Detail: "Kubernetes child scopes must be namespace:<name>"}
			}
			normalized, e := NamespaceScope(&ns)
			if e != nil {
				return e
			}
			if normalized == nil || *normalized != child {
				return core.Error{Kind: core.Invalid, Detail: "invalid namespace scope"}
			}
		}
		for _, op := range append(append([]string{}, rule.Operations...), rule.GrantableOperations...) {
			if op == "configure" || op == "manage_access" || op == "k9s" {
				return core.Error{Kind: core.Invalid, Detail: "cluster configuration and k9s require unrestricted cluster scope"}
			}
		}
	}
	return nil
}
func ReadOperation(kind Kind) string {
	switch kind {
	case Pods, Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs, CronJobs, Rollouts, Applications:
		return "workloads_view"
	case Secrets:
		return "secrets_view"
	}
	return "resources_view"
}
func ActionOperation(action string) (string, error) {
	switch trim(action) {
	case "restart", "argocd_app_restart":
		return "restart", nil
	case "scale":
		return "scale", nil
	case "delete_pod":
		return "delete", nil
	case "rollout_status":
		return "workloads_view", nil
	case "rollout_undo", "rollout_pause", "rollout_resume", "rollout_promote", "rollout_abort", "rollout_retry", "argocd_sync", "argocd_refresh", "argocd_terminate_op", "cronjob_trigger", "cronjob_suspend", "cronjob_resume":
		return "apply", nil
	}
	return "", core.Error{Kind: core.Invalid, Detail: "unknown Kubernetes action"}
}

type Access struct{ store *state.Store }

func NewAccess(store *state.Store) *Access { return &Access{store} }
func (a *Access) Allowed(ctx context.Context, user identity.User, id, operation string, ns *string) (bool, error) {
	cap, e := access.NewGrantsRepo(a.store).CapabilityOf(ctx, user, access.Kubernetes)
	if e != nil {
		return false, e
	}
	if cap < access.View {
		return false, nil
	}
	child, e := NamespaceScope(ns)
	if e != nil {
		return false, e
	}
	decision, e := access.NewResourceAccess(a.store).Evaluate(ctx, user, access.ResourceRef{Kind: access.K8sCluster, ID: id, Child: child}, operation)
	if e != nil {
		var d core.Error
		if errors.As(e, &d) && d.Kind == core.NotFound {
			return false, nil
		}
		return false, e
	}
	return decision.Allowed, nil
}
func (a *Access) Check(ctx context.Context, user identity.User, id, operation string, ns *string) error {
	discover, e := a.Allowed(ctx, user, id, "discover", nil)
	if e != nil {
		return e
	}
	if !discover {
		return core.Error{Kind: core.NotFound, Detail: "Kubernetes cluster"}
	}
	allowed, e := a.Allowed(ctx, user, id, operation, ns)
	if e != nil {
		return e
	}
	if !allowed {
		return core.Error{Kind: core.Forbidden, Detail: "cluster does not allow " + operation + " for this namespace"}
	}
	return nil
}
func (a *Access) CheckK9s(ctx context.Context, user identity.User, id string) error {
	for _, op := range []string{"k9s", "workloads_view", "resources_view", "secrets_view", "logs", "metrics", "exec", "apply", "scale", "restart", "delete"} {
		if e := a.Check(ctx, user, id, op, nil); e != nil {
			return e
		}
	}
	return nil
}
func (a *Access) Initialize(ctx context.Context, user identity.User, id string) error {
	cap, e := access.NewGrantsRepo(a.store).CapabilityOf(ctx, user, access.Kubernetes)
	if e != nil {
		return e
	}
	ops := []string{}
	for _, op := range access.OperationsFor(access.K8sCluster) {
		need := access.View
		switch op {
		case "configure", "manage_access", "k9s":
			need = access.Admin
		case "exec", "apply", "scale", "restart", "delete":
			need = access.Edit
		}
		if cap >= need {
			ops = append(ops, op)
		}
	}
	_, e = access.NewResourceAccessRepo(a.store).InitializeOwnerPolicy(ctx, access.K8sCluster, id, user.ID, ops, ops, access.AccessActor{RealUserID: user.ID})
	return e
}
func (a *Access) CanConfigure(ctx context.Context, user identity.User, id string) (bool, error) {
	allowed, e := a.Allowed(ctx, user, id, "configure", nil)
	if e != nil || !allowed {
		return false, e
	}
	policy, e := access.NewResourceAccessRepo(a.store).GetPolicy(ctx, access.K8sCluster, id)
	if e != nil {
		return false, e
	}
	if policy.Mode != access.Legacy {
		return true, nil
	}
	cap, e := access.NewGrantsRepo(a.store).CapabilityOf(ctx, user, access.Kubernetes)
	return cap >= access.Admin, e
}
func RequireSetupAuthority(ctx context.Context, user identity.User) error {
	if auth.RootAuthority(ctx, user) && !user.Disabled {
		return nil
	}
	if user.IsRoot && !user.Disabled {
		return auth.RootRefusal(ctx)
	}
	return core.Error{Kind: core.Forbidden, Detail: "only root can attach or change native cloud credentials"}
}

type Evaluator struct {
	store   *state.Store
	user    identity.User
	groups  []string
	hasTier bool
}

func (a *Access) LoadEvaluator(ctx context.Context, user identity.User) (*Evaluator, error) {
	cap, e := access.NewGrantsRepo(a.store).CapabilityOf(ctx, user, access.Kubernetes)
	if e != nil {
		return nil, e
	}
	out := &Evaluator{store: a.store, user: user, hasTier: cap >= access.View}
	if out.hasTier {
		out.groups, e = access.NewResourceAccessRepo(a.store).GroupsForUser(ctx, user.ID)
	}
	return out, e
}
func (e *Evaluator) Policy(ctx context.Context, id string) (*access.AccessPolicy, error) {
	if !e.hasTier {
		return nil, nil
	}
	policy, err := access.NewResourceAccessRepo(e.store).GetLivePolicy(ctx, access.K8sCluster, id)
	if err != nil {
		var d core.Error
		if errors.As(err, &d) && d.Kind == core.NotFound {
			return nil, nil
		}
		return nil, err
	}
	return &policy, nil
}
func (e *Evaluator) Allows(policy access.AccessPolicy, id, op string, ns *string) bool {
	child, err := NamespaceScope(ns)
	if err != nil {
		return false
	}
	decision, err := access.EvaluatePolicy(e.user.ID, e.user.IsRoot, e.user.Disabled, e.groups, policy, access.ResourceRef{Kind: access.K8sCluster, ID: id, Child: child}, op)
	return err == nil && decision.Allowed
}
func namespacesAllowingAnyIn(user identity.User, groups []string, policy access.AccessPolicy, id string, operations, namespaces []string) []bool {
	out := make([]bool, len(namespaces))
	e := Evaluator{user: user, groups: groups}
	for i, ns := range namespaces {
		for _, op := range operations {
			if e.Allows(policy, id, op, &ns) {
				out[i] = true
				break
			}
		}
	}
	return out
}
func (a *Access) NamespacesAllowingAny(ctx context.Context, user identity.User, id string, operations, namespaces []string) ([]bool, error) {
	loaded, e := a.LoadEvaluator(ctx, user)
	if e != nil {
		return nil, e
	}
	policy, e := loaded.Policy(ctx, id)
	if e != nil {
		return nil, e
	}
	if policy == nil {
		return make([]bool, len(namespaces)), nil
	}
	return namespacesAllowingAnyIn(user, loaded.groups, *policy, id, operations, namespaces), nil
}
