package accesshttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/k8s"
	"otto/internal/mcprepo"
)

type EffectiveAccess struct {
	Kind       access.ResourceKind              `json:"kind"`
	ResourceID string                           `json:"resource_id"`
	UserID     string                           `json:"user_id"`
	Child      *string                          `json:"child"`
	Mode       access.AccessMode                `json:"mode"`
	Operations map[string]access.AccessDecision `json:"operations"`
}

func (h *Handler) workspace(ctx context.Context, kind access.ResourceKind, id string) (*string, error) {
	switch kind {
	case access.Connection:
		c, e := connectionsrepo.New(h.o.Store).Get(ctx, id)
		return c.WorkspaceID, e
	case access.MCPServer:
		c, e := mcprepo.NewRegistry(h.o.Store).Get(ctx, id)
		return &c.WorkspaceID, e
	case access.AWSAccount:
		_, e := aws.NewAccountRepo(h.o.Store).Get(ctx, id)
		return nil, e
	case access.K8sCluster:
		_, e := k8s.NewClustersRepo(h.o.Store).Get(ctx, id)
		return nil, e
	}
	return nil, core.Error{Kind: core.Invalid, Detail: "invalid resource kind"}
}
func featureFor(kind access.ResourceKind, op string) access.Feature {
	switch kind {
	case access.Connection:
		if strings.HasPrefix(op, "db_") || strings.HasPrefix(op, "change_") {
			return access.Database
		}
		return access.Connections
	case access.MCPServer:
		return access.Mcp
	case access.K8sCluster:
		return access.Kubernetes
	case access.AWSAccount:
		switch strings.Split(op, "_")[0] {
		case "s3":
			return access.AwsS3
		case "sqs":
			return access.AwsSqs
		case "ec2":
			return access.AwsEc2
		case "athena":
			return access.AwsAthena
		case "eks":
			return access.AwsEks
		case "rds":
			return access.AwsRds
		}
		return access.Aws
	}
	return ""
}
func (h *Handler) pageAccess(ctx context.Context, user identity.User, kind access.ResourceKind, id, op string) error {
	ws, e := h.workspace(ctx, kind, id)
	if e != nil {
		return e
	}
	if user.Disabled {
		return forbidden("account disabled")
	}
	if e = h.grants.CheckGlobal(ctx, user, featureFor(kind, op), access.View, "page access is disabled"); e != nil {
		return e
	}
	if kind == access.AWSAccount {
		if e = h.grants.CheckGlobal(ctx, user, access.Aws, access.View, "AWS page access is disabled"); e != nil {
			return e
		}
	}
	if ws != nil {
		role, e := h.roles.RoleOf(ctx, user, *ws)
		if e != nil {
			return e
		}
		if role == nil || access.CapabilityForRole(*role) < access.View {
			// Shared MCP tool pages need discover/invoke capabilities.
			// Configuration and resource access stay home-owned.
			if kind == access.MCPServer && (op == "discover" || op == "invoke") {
				workspace, err := mcprepo.NewRegistry(h.o.Store).SharedWorkspace(ctx, id, user.ID)
				if err != nil {
					return err
				}
				if workspace != "" {
					return nil
				}
			}
			return core.Error{Kind: core.NotFound, Detail: "resource"}
		}
	}
	return nil
}
func legacyCapability(op string) access.Capability {
	switch op {
	case "manage_access", "configure", "approve", "change_approve":
		return access.Admin
	case "discover", "db_browse", "logs", "metrics", "resources_view", "workloads_view", "secrets_view", "s3_buckets", "s3_list", "s3_read", "sftp_read":
		return access.View
	}
	if strings.HasSuffix(op, "_view") {
		return access.View
	}
	return access.Edit
}
func (h *Handler) decisionsBatch(ctx context.Context, user identity.User, p access.AccessPolicy, children []*string, groups []string) ([]EffectiveAccess, error) {
	ceilings := map[string]string{}
	for _, op := range access.OperationsFor(p.Kind) {
		if e := h.pageAccess(ctx, user, p.Kind, p.ResourceID, op); e != nil {
			ceilings[op] = e.Error()
			continue
		}
		if p.Mode == access.Legacy && !user.IsRoot {
			cap, e := h.grants.CapabilityOf(ctx, user, featureFor(p.Kind, op))
			if e != nil {
				return nil, e
			}
			need := legacyCapability(op)
			if cap < need {
				ceilings[op] = "legacy access requires " + need.String()
				continue
			}
			if p.Kind == access.MCPServer && op == "invoke" {
				editable, e := mcprepo.NewRegistry(h.o.Store).HasReachableEditor(ctx, p.ResourceID, user.ID)
				if e != nil {
					return nil, e
				}
				if !editable {
					ceilings[op] = "legacy MCP invocation requires an editor role in a reachable workspace"
				}
			}
		}
	}
	out := make([]EffectiveAccess, 0, len(children))
	for _, child := range children {
		v := EffectiveAccess{p.Kind, p.ResourceID, user.ID, child, p.Mode, map[string]access.AccessDecision{}}
		for _, op := range access.OperationsFor(p.Kind) {
			d, e := access.EvaluatePolicy(user.ID, user.IsRoot, user.Disabled, groups, p, access.ResourceRef{Kind: p.Kind, ID: p.ResourceID, Child: child}, op)
			if e != nil {
				return nil, e
			}
			if reason, ok := ceilings[op]; ok {
				d.Allowed = false
				d.Reason = reason
			}
			v.Operations[op] = d
		}
		out = append(out, v)
	}
	return out, nil
}
func (h *Handler) decisions(ctx context.Context, user identity.User, p access.AccessPolicy, child *string) (EffectiveAccess, error) {
	groups, e := h.repo.GroupsForUser(ctx, user.ID)
	if e != nil {
		return EffectiveAccess{}, e
	}
	out, e := h.decisionsBatch(ctx, user, p, []*string{child}, groups)
	if e != nil {
		return EffectiveAccess{}, e
	}
	return out[0], nil
}
func clearIDs(v *EffectiveAccess) {
	for op, d := range v.Operations {
		d.MatchedRuleIDs = []string{}
		v.Operations[op] = d
	}
}
func effectiveQuery(w http.ResponseWriter, r *http.Request) (*string, *string, bool) {
	var child, user *string
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		key, value, _ := strings.Cut(pair, "=")
		key = formDecode(key)
		if key != "child" && key != "user_id" {
			continue
		}
		value = formDecode(value)
		target := &child
		if key == "user_id" {
			target = &user
		}
		if *target != nil {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+key+"`")
			return nil, nil, false
		}
		*target = &value
	}
	return child, user, true
}
func (h *Handler) capabilities(w http.ResponseWriter, r *http.Request, a auth.Context, kind access.ResourceKind, id string) {
	child, _, ok := effectiveQuery(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	u := a.EffectiveUser
	if e := h.pageAccess(ctx, u, kind, id, "discover"); e != nil {
		problem(w, e)
		return
	}
	p, e := h.repo.GetPolicy(ctx, kind, id)
	if e != nil {
		problem(w, e)
		return
	}
	d, e := h.resources.Evaluate(ctx, u, access.ResourceRef{Kind: kind, ID: id}, "discover")
	if e != nil {
		problem(w, e)
		return
	}
	if !d.Allowed {
		problem(w, core.Error{Kind: core.NotFound, Detail: "resource"})
		return
	}
	out, e := h.decisions(ctx, u, p, child)
	if e != nil {
		problem(w, e)
		return
	}
	clearIDs(&out)
	respond(w, 200, out)
}
func (h *Handler) capabilitiesBatch(w http.ResponseWriter, r *http.Request, a auth.Context, kind access.ResourceKind, id string) {
	values, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "CapabilitiesBatchRequest", Fields: []httpjson.Field{{Name: "children", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.String}}}})
	if !ok {
		return
	}
	var children []string
	_ = json.Unmarshal(values["children"], &children)
	invalid := len(children) > 1000
	for _, c := range children {
		invalid = invalid || len(c) > 4096
	}
	if invalid {
		problem(w, core.Error{Kind: core.Invalid, Detail: "at most 1000 children of at most 4096 bytes each"})
		return
	}
	ctx := r.Context()
	u := a.EffectiveUser
	if e := h.pageAccess(ctx, u, kind, id, "discover"); e != nil {
		problem(w, e)
		return
	}
	p, e := h.repo.GetLivePolicy(ctx, kind, id)
	if e != nil {
		problem(w, e)
		return
	}
	groups, e := h.repo.GroupsForUser(ctx, u.ID)
	if e != nil {
		problem(w, e)
		return
	}
	d, e := access.EvaluatePolicy(u.ID, u.IsRoot, u.Disabled, groups, p, access.ResourceRef{Kind: kind, ID: id}, "discover")
	if e != nil {
		problem(w, e)
		return
	}
	if !d.Allowed {
		problem(w, core.Error{Kind: core.NotFound, Detail: "resource"})
		return
	}
	scopes := make([]*string, len(children))
	for i := range children {
		scopes[i] = &children[i]
	}
	out, e := h.decisionsBatch(ctx, u, p, scopes, groups)
	if e != nil {
		problem(w, e)
		return
	}
	for i := range out {
		clearIDs(&out[i])
	}
	respond(w, 200, out)
}

const maxBatchResources = 1000

func (h *Handler) ownCapabilities(ctx context.Context, u identity.User, groups []string, kind access.ResourceKind, id string) (*EffectiveAccess, error) {
	if e := h.pageAccess(ctx, u, kind, id, "discover"); e != nil {
		var ce core.Error
		if errors.As(e, &ce) && (ce.Kind == core.NotFound || ce.Kind == core.Forbidden) {
			return nil, nil
		}
		return nil, e
	}
	p, e := h.repo.GetLivePolicy(ctx, kind, id)
	if e != nil {
		return nil, e
	}
	d, e := access.EvaluatePolicy(u.ID, u.IsRoot, u.Disabled, groups, p, access.ResourceRef{Kind: kind, ID: id}, "discover")
	if e != nil {
		return nil, e
	}
	if !d.Allowed {
		return nil, nil
	}
	entries, e := h.decisionsBatch(ctx, u, p, []*string{nil}, groups)
	if e != nil {
		return nil, e
	}
	entry := entries[0]
	clearIDs(&entry)
	return &entry, nil
}

func (h *Handler) resourcesCapabilities(w http.ResponseWriter, r *http.Request, a auth.Context, kind access.ResourceKind) {
	values, ok := httpjson.Decode(w, r, httpjson.Schema{
		Name:   "ResourcesCapabilitiesRequest",
		Fields: []httpjson.Field{{Name: "ids", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.String}}},
	})
	if !ok {
		return
	}
	var ids []string
	_ = json.Unmarshal(values["ids"], &ids)
	if len(ids) > maxBatchResources {
		problem(w, core.Error{Kind: core.Invalid, Detail: "at most 1000 resources per request"})
		return
	}
	u := a.EffectiveUser
	if u.Disabled {
		problem(w, forbidden("account disabled"))
		return
	}
	ctx := r.Context()
	groups, e := h.repo.GroupsForUser(ctx, u.ID)
	if e != nil {
		problem(w, e)
		return
	}
	out := make([]*EffectiveAccess, 0, len(ids))
	for _, id := range ids {
		entry, e := h.ownCapabilities(ctx, u, groups, kind, id)
		if e != nil {
			problem(w, e)
			return
		}
		out = append(out, entry)
	}
	respond(w, 200, out)
}
