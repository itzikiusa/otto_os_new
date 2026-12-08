package accesshttp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/k8s"
	"otto/internal/orderedjson"
	"otto/internal/sessionmcp"
)

func (h *Handler) management(ctx context.Context, u identity.User, kind access.ResourceKind, id string) (access.AccessPolicy, error) {
	if e := h.pageAccess(ctx, u, kind, id, "manage_access"); e != nil {
		return access.AccessPolicy{}, e
	}
	p, e := h.repo.GetPolicy(ctx, kind, id)
	if e != nil {
		return p, e
	}
	if !u.IsRoot {
		if p.Mode == access.Legacy {
			return p, forbidden("root must configure legacy access")
		}
		resource := access.ResourceRef{Kind: kind, ID: id}
		d, e := h.resources.Evaluate(ctx, u, resource, "discover")
		if e != nil {
			return p, e
		}
		if !d.Allowed {
			return p, core.Error{Kind: core.NotFound, Detail: "resource"}
		}
		if e = h.resources.Check(ctx, u, resource, "manage_access"); e != nil {
			return p, e
		}
	}
	return p, nil
}
func policyInput(w http.ResponseWriter, r *http.Request) (access.AccessPolicy, *string, bool) {
	schema := access.AccessPolicySchema()
	values, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "PolicyInput", Fields: []httpjson.Field{{Name: "policy", Kind: httpjson.Struct, Required: true, Schema: &schema}, {Name: "preview_token", Kind: httpjson.String, Nullable: true}}})
	if !ok {
		return access.AccessPolicy{}, nil, false
	}
	var p access.AccessPolicy
	if e := json.Unmarshal(values["policy"], &p); e != nil {
		problem(w, e)
		return p, nil, false
	}
	return p, httpjson.StringField(values, "preview_token"), true
}
func validateResourcePolicy(p access.AccessPolicy) error {
	switch p.Kind {
	case access.AWSAccount:
		return aws.ValidatePolicy(p)
	case access.K8sCluster:
		return k8s.ValidateClusterPolicy(p)
	}
	return nil
}
func (h *Handler) effective(w http.ResponseWriter, r *http.Request, a auth.Context, kind access.ResourceKind, id string) {
	child, user, ok := effectiveQuery(w, r)
	if !ok {
		return
	}
	p, e := h.management(r.Context(), a.EffectiveUser, kind, id)
	if e != nil {
		problem(w, e)
		return
	}
	target := a.EffectiveUser.ID
	if user != nil {
		target = *user
	}
	u, e := identity.New(h.o.Store).Get(r.Context(), target)
	if e != nil {
		problem(w, e)
		return
	}
	out, e := h.decisions(r.Context(), u, p, child)
	if e != nil {
		problem(w, e)
		return
	}
	respond(w, 200, out)
}
func (h *Handler) subjects(w http.ResponseWriter, r *http.Request, a auth.Context, kind access.ResourceKind, id string) {
	if _, e := h.management(r.Context(), a.EffectiveUser, kind, id); e != nil {
		problem(w, e)
		return
	}
	users, e := identity.New(h.o.Store).List(r.Context())
	if e != nil {
		problem(w, e)
		return
	}
	type subject struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
		Username    string `json:"username"`
	}
	out := []subject{}
	for _, u := range users {
		if !u.Disabled {
			out = append(out, subject{u.ID, u.DisplayName, u.Username})
		}
	}
	groups, e := h.repo.ListGroups(r.Context())
	if e != nil {
		problem(w, e)
		return
	}
	roles, e := h.repo.ListRoles(r.Context())
	if e != nil {
		problem(w, e)
		return
	}
	respond(w, 200, struct {
		Users  []subject            `json:"users"`
		Groups []access.AccessGroup `json:"groups"`
		Roles  []access.AccessRole  `json:"roles"`
	}{out, groups, roles})
}

type PreviewChild struct {
	Child  string                           `json:"child"`
	Before map[string]access.AccessDecision `json:"before"`
	After  map[string]access.AccessDecision `json:"after"`
}
type PreviewChange struct {
	UserID      string                           `json:"user_id"`
	DisplayName string                           `json:"display_name"`
	Before      map[string]access.AccessDecision `json:"before"`
	After       map[string]access.AccessDecision `json:"after"`
	Children    []PreviewChild                   `json:"children"`
}
type AccessPreview struct {
	Token    string          `json:"token"`
	Revision int64           `json:"revision"`
	Changes  []PreviewChange `json:"changes"`
	Issues   []string        `json:"issues"`
}

func (h *Handler) retire(ctx context.Context, id string, apply bool) error {
	if h.o.RetireMCP == nil {
		return core.Error{Kind: core.Internal, Detail: "MCP launcher retirement is not configured"}
	}
	return h.o.RetireMCP(ctx, id, apply)
}
func (h *Handler) buildPreview(ctx context.Context, u identity.User, old, next access.AccessPolicy) (AccessPreview, error) {
	if e := access.ValidatePolicy(next); e != nil {
		return AccessPreview{}, e
	}
	issues := []string{}
	if e := validateResourcePolicy(next); e != nil {
		issues = append(issues, e.Error())
	}
	if next.Kind == access.Connection && next.Mode == access.Enforced && u.IsRoot && h.o.DB != nil {
		if e := h.o.DB.ValidateAccessPolicy(ctx, next, u.ID); e != nil {
			issues = append(issues, e.Error())
		}
	}
	if next.Kind == access.MCPServer && old.Mode == access.Legacy && next.Mode == access.Enforced {
		if e := h.retire(ctx, next.ResourceID, false); e != nil {
			issues = append(issues, e.Error())
		}
	}
	set := map[string]bool{}
	for _, p := range []access.AccessPolicy{old, next} {
		for _, r := range p.Rules {
			if r.Children != nil {
				for _, c := range *r.Children {
					set[c] = true
				}
			}
		}
	}
	children := make([]string, 0, len(set))
	for c := range set {
		children = append(children, c)
	}
	sort.Strings(children)
	users, e := identity.New(h.o.Store).List(ctx)
	if e != nil {
		return AccessPreview{}, e
	}
	changes := make([]PreviewChange, 0, len(users))
	for _, user := range users {
		before, e := h.decisions(ctx, user, old, nil)
		if e != nil {
			return AccessPreview{}, e
		}
		after, e := h.decisions(ctx, user, next, nil)
		if e != nil {
			return AccessPreview{}, e
		}
		change := PreviewChange{user.ID, user.DisplayName, before.Operations, after.Operations, []PreviewChild{}}
		for _, c := range children {
			b, e := h.decisions(ctx, user, old, &c)
			if e != nil {
				return AccessPreview{}, e
			}
			a, e := h.decisions(ctx, user, next, &c)
			if e != nil {
				return AccessPreview{}, e
			}
			change.Children = append(change.Children, PreviewChild{c, b.Operations, a.Operations})
		}
		changes = append(changes, change)
	}
	// The tuple has ordered structs, BTree operation maps and no floats. Decode
	// then source-render the generated JSON to retain Serde's literal Unicode
	// and HTML characters in the cryptographic preview material.
	raw, e := json.Marshal([]any{old, next, changes})
	if e != nil {
		return AccessPreview{}, e
	}
	value, e := orderedjson.Decode(raw)
	if e != nil {
		return AccessPreview{}, e
	}
	raw, e = orderedjson.Marshal(value)
	if e != nil {
		return AccessPreview{}, e
	}
	sum := sha256.Sum256(raw)
	return AccessPreview{hex.EncodeToString(sum[:]), old.Revision, changes, issues}, nil
}
func (h *Handler) preview(w http.ResponseWriter, r *http.Request, a auth.Context, kind access.ResourceKind, id string) {
	p, _, ok := policyInput(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	old, e := h.management(ctx, a.EffectiveUser, kind, id)
	if e != nil {
		problem(w, e)
		return
	}
	if p.Kind != kind || p.ResourceID != id || p.Revision != old.Revision {
		problem(w, core.Error{Kind: core.Conflict, Detail: "access changed; reload before preview"})
		return
	}
	groups, e := h.repo.GroupsForUser(ctx, a.EffectiveUser.ID)
	if e != nil {
		problem(w, e)
		return
	}
	if e = validateDelegation(a.EffectiveUser, groups, old, p); e != nil {
		problem(w, e)
		return
	}
	out, e := h.buildPreview(ctx, a.EffectiveUser, old, p)
	if e != nil {
		problem(w, e)
		return
	}
	respond(w, 200, out)
}
func (h *Handler) putPolicy(w http.ResponseWriter, r *http.Request, a auth.Context, kind access.ResourceKind, id string) {
	p, token, ok := policyInput(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if kind == access.MCPServer {
		lease, e := sessionmcp.ActivationGate().Write(ctx)
		if e != nil {
			problem(w, e)
			return
		}
		defer lease.Release()
	}
	old, e := h.management(ctx, a.EffectiveUser, kind, id)
	if e != nil {
		problem(w, e)
		return
	}
	if p.Kind != kind || p.ResourceID != id || p.Revision != old.Revision {
		problem(w, core.Error{Kind: core.Conflict, Detail: "access changed; reload before saving"})
		return
	}
	if e = access.ValidatePolicy(p); e != nil {
		problem(w, e)
		return
	}
	if e = validateResourcePolicy(p); e != nil {
		problem(w, e)
		return
	}
	groups, e := h.repo.GroupsForUser(ctx, a.EffectiveUser.ID)
	if e != nil {
		problem(w, e)
		return
	}
	if e = validateDelegation(a.EffectiveUser, groups, old, p); e != nil {
		problem(w, e)
		return
	}
	if old.Mode != p.Mode {
		if e = root(r, a); e != nil {
			problem(w, e)
			return
		}
		preview, e := h.buildPreview(ctx, a.EffectiveUser, old, p)
		if e != nil {
			problem(w, e)
			return
		}
		if token == nil || *token != preview.Token {
			problem(w, core.Error{Kind: core.Conflict, Detail: "review the current access preview before changing enforcement"})
			return
		}
		if len(preview.Issues) > 0 {
			problem(w, core.Error{Kind: core.Invalid, Detail: strings.Join(preview.Issues, "; ")})
			return
		}
	}
	for _, rule := range p.Rules {
		if rule.CredentialConnectionID == nil {
			continue
		}
		if !a.EffectiveUser.IsRoot {
			var existing *string
			for _, r := range old.Rules {
				if r.ID == rule.ID {
					existing = r.CredentialConnectionID
					break
				}
			}
			if !ptrEqual(existing, rule.CredentialConnectionID) {
				problem(w, forbidden("only root can assign execution credentials"))
				return
			}
		}
		if _, e = connectionsrepo.New(h.o.Store).Get(ctx, *rule.CredentialConnectionID); e != nil {
			problem(w, e)
			return
		}
	}
	if kind == access.Connection && p.Mode == access.Enforced && a.EffectiveUser.IsRoot && h.o.DB != nil {
		if e = h.o.DB.ValidateAccessPolicy(ctx, p, a.EffectiveUser.ID); e != nil {
			problem(w, e)
			return
		}
	}
	if kind == access.MCPServer && old.Mode == access.Legacy && p.Mode == access.Enforced {
		if e = h.retire(ctx, id, true); e != nil {
			problem(w, e)
			return
		}
	}
	out, e := h.repo.PutPolicy(ctx, p, old.Revision, actor(a))
	if e != nil {
		problem(w, e)
		return
	}
	respond(w, 200, out)
}
