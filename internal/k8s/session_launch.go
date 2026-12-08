package k8s

import (
	"context"
	"encoding/json"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"strings"
)

type CommandSpawner func(context.Context, string, string, string, pty.CommandSpec, string, json.RawMessage) (sessionmodel.Session, error)

func (f CommandSpawner) SpawnCommand(ctx context.Context, workspace, user, provider string, spec pty.CommandSpec, title string, meta json.RawMessage) (sessionmodel.Session, error) {
	return f(ctx, workspace, user, provider, spec, title, meta)
}
func (s *ClusterService) Exec(ctx context.Context, user identity.User, cluster Cluster, req ExecRequest) (sessionmodel.Session, error) {
	if e := s.security.Check(ctx, user, cluster.ID, "exec", &req.NS); e != nil {
		return sessionmodel.Session{}, e
	}
	k, e := s.KubectlFor(ctx, cluster)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	spec, e := ExecSpec(k, req)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	title := strings.TrimSpace(req.Pod) + " · " + strings.TrimSpace(req.NS)
	meta := map[string]any{"k8s": map[string]any{"cluster_id": cluster.ID, "cluster_name": cluster.Name, "ns": strings.TrimSpace(req.NS), "pod": strings.TrimSpace(req.Pod), "container": cleanOptional(req.Container), "mode": "exec"}}
	if s.spawner == nil {
		return sessionmodel.Session{}, core.Error{Kind: core.Internal, Detail: "Kubernetes session manager not configured"}
	}
	return s.spawner.SpawnCommand(ctx, req.WorkspaceID, user.ID, "k8s", spec, title, json.RawMessage(actionJSON(meta)))
}
func (s *ClusterService) K9s(ctx context.Context, user identity.User, cluster Cluster, req K9sRequest) (sessionmodel.Session, error) {
	if e := s.security.CheckK9s(ctx, user, cluster.ID); e != nil {
		return sessionmodel.Session{}, e
	}
	bin := s.locator.Locate(K9sTool, s.dataDir)
	if bin == nil {
		return sessionmodel.Session{}, core.Error{Kind: core.Invalid, Detail: NotInstalledMessage("k9s")}
	}
	if _, e := s.KubectlFor(ctx, cluster); e != nil {
		return sessionmodel.Session{}, e
	}
	env, e := s.AWSEnvFor(ctx, cluster)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	spec := K9sSpec(*bin, cluster, env, req.NS)
	meta := map[string]any{"k8s": map[string]any{"cluster_id": cluster.ID, "cluster_name": cluster.Name, "ns": cleanOptional(req.NS), "mode": "k9s"}}
	if s.spawner == nil {
		return sessionmodel.Session{}, core.Error{Kind: core.Internal, Detail: "Kubernetes session manager not configured"}
	}
	return s.spawner.SpawnCommand(ctx, req.WorkspaceID, user.ID, "k8s", spec, "k9s · "+cluster.Name, json.RawMessage(actionJSON(meta)))
}
