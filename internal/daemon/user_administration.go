package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"otto/internal/telemetryrequest"
	"strings"
	"unicode/utf8"

	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/mcp/caller"
	"otto/internal/orderedjson"
	"otto/internal/rbac"
	"otto/internal/serdejson"
	"otto/internal/state"
	"strconv"
)

type userAdministrationRoute struct{ kind, rawID, allow, template string }

func matchUserAdministration(path string) (userAdministrationRoute, bool) {
	if path == "/api/v1/admin/impersonate/stop" {
		return userAdministrationRoute{kind: "stop", allow: "POST", template: path}, true
	}
	if singleChild(path, "/api/v1/admin/impersonate/") {
		return userAdministrationRoute{kind: "start", rawID: strings.TrimPrefix(path, "/api/v1/admin/impersonate/"), allow: "POST", template: "/api/v1/admin/impersonate/{user_id}"}, true
	}
	const prefix = "/api/v1/users/"
	if tail, ok := strings.CutPrefix(path, prefix); ok {
		id, rest, found := strings.Cut(tail, "/")
		if found && id != "" && rest == "grants" {
			return userAdministrationRoute{kind: "grants", rawID: id, allow: "GET,HEAD,PUT", template: "/api/v1/users/{id}/grants"}, true
		}
	}
	return userAdministrationRoute{}, false
}

// This owner borrows the actual selected token/grant/user/audit repositories.
// Its only owned work is accepted HTTP IO, joined before the Store closes.
func composeUserAdministration(ctx context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy) (*borrowedHTTP, error) {
	if ctx == nil || store == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) {
		return nil, errors.New("user administration requires actual shared state, authentication, grants and lifetime")
	}
	resolve := memoryHTTPResolve(tokens)
	users := identity.New(store)
	ledger := audit.New(store)
	leaf := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, found := matchUserAdministration(r.URL.EscapedPath())
		if !found {
			http.NotFound(w, r)
			return
		}
		a, e := resolve(r)
		if e != nil {
			userAdministrationProblem(w, r, e)
			return
		}
		if a.MCPOnly {
			userAdministrationProblem(w, r, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		read := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
		// Source route_class labels administration writes, except self-scoped stop.
		if !read && route.kind != "stop" && !caller.IsHuman(a) {
			userAdministrationProblem(w, r, forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"))
			return
		}
		if !agentpolicy.ReadOnlyRouteAllowed(r.Method, route.template) {
			if e = policy.managedWrite(r, a); e != nil {
				userAdministrationProblem(w, r, e)
				return
			}
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			userAdministrationProblem(w, r, forbidden(detail))
			return
		}
		if route.kind != "stop" {
			if e = policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Users, access.Admin, "requires users:admin"); e != nil {
				userAdministrationProblem(w, r, e)
				return
			}
		}
		allowed := false
		for _, method := range strings.Split(route.allow, ",") {
			allowed = allowed || method == r.Method
		}
		if !allowed {
			w.Header().Set("Allow", route.allow)
			w.WriteHeader(405)
			return
		}
		id := route.rawID
		if route.kind != "stop" {
			id, e = url.PathUnescape(id)
			if e != nil || !utf8.ValidString(id) {
				key := "id"
				if route.kind == "start" {
					key = "user_id"
				}
				httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+key+"`")
				return
			}
		}
		record := func(actor, action, target string, detail any) {
			raw, err := orderedjson.Marshal(detail)
			if err == nil {
				v := json.RawMessage(raw)
				if _, err := ledger.Insert(r.Context(), audit.NewAuditEntry{UserID: &actor, Action: action, Target: &target, Detail: &v}); err != nil {
					slog.WarnContext(r.Context(), "audit insert failed (best-effort)", "action", action, "error", err)
				}
			}
		}
		switch route.kind {
		case "grants":
			var entries []userAdministrationGrant
			if r.Method == http.MethodPut {
				fields, ok := httpjson.Decode(w, r, userAdministrationGrantSchema)
				if !ok {
					return
				}
				var rawEntries []json.RawMessage
				_ = json.Unmarshal(fields["grants"], &rawEntries)
				entries = make([]userAdministrationGrant, 0, len(rawEntries))
				for _, raw := range rawEntries {
					known, err := serdejson.Parse(raw, userAdministrationGrantEntrySchema)
					if err != nil {
						userAdministrationProblem(w, r, core.Error{Kind: core.Internal, Detail: err.Error()})
						return
					}
					var entry userAdministrationGrant
					_ = json.Unmarshal(known["feature"], &entry.Feature)
					_ = json.Unmarshal(known["capability"], &entry.Capability)
					entries = append(entries, entry)
				}
			}
			if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
				userAdministrationProblem(w, r, auth.RootRefusal(r.Context()))
				return
			}
			if r.Method == http.MethodPut && !caller.IsHuman(a) {
				userAdministrationProblem(w, r, forbidden("a person signed in to Otto must do this — an agent session's, MCP or share credential cannot"))
				return
			}
			if _, e = users.Get(r.Context(), id); e != nil {
				userAdministrationProblem(w, r, e)
				return
			}
			old, e := policy.grants.GrantsFor(r.Context(), id)
			if e != nil {
				userAdministrationProblem(w, r, e)
				return
			}
			if r.Method != http.MethodPut {
				userAdministrationJSON(w, r, 200, map[string]any{"grants": encodeUserAdministrationGrants(old)})
				return
			}
			pairs := make([]access.Grant, 0, len(entries))
			for _, entry := range entries {
				feature, ok := access.ParseFeature(entry.Feature)
				if !ok {
					userAdministrationProblem(w, r, core.Error{Kind: core.Invalid, Detail: "unknown feature '" + entry.Feature + "'"})
					return
				}
				capability, ok := access.ParseCapability(entry.Capability)
				if !ok {
					userAdministrationProblem(w, r, core.Error{Kind: core.Invalid, Detail: "unknown capability '" + entry.Capability + "'"})
					return
				}
				pairs = append(pairs, access.Grant{Feature: feature, Capability: capability})
			}
			if e = policy.grants.SetGrants(r.Context(), id, pairs); e != nil {
				userAdministrationProblem(w, r, e)
				return
			}
			encoded := encodeUserAdministrationGrants(pairs)
			record(a.EffectiveUser.ID, "grant.changed", id, map[string]any{"old": encodeUserAdministrationGrants(old), "new": encoded})
			userAdministrationJSON(w, r, 200, map[string]any{"grants": encoded})
		case "start":
			if !caller.IsHuman(a) {
				userAdministrationProblem(w, r, forbidden("a person signed in to Otto must do this — an agent session's, MCP or share credential cannot"))
				return
			}
			if a.RealUser.ID != a.EffectiveUser.ID {
				userAdministrationProblem(w, r, forbidden("cannot impersonate while impersonating"))
				return
			}
			target, e := users.Get(r.Context(), id)
			if e != nil {
				userAdministrationProblem(w, r, e)
				return
			}
			if target.ID == a.RealUser.ID {
				userAdministrationProblem(w, r, forbidden("cannot impersonate yourself"))
				return
			}
			if target.Disabled {
				userAdministrationProblem(w, r, forbidden("target user is disabled"))
				return
			}
			if target.IsRoot {
				userAdministrationProblem(w, r, forbidden("cannot impersonate the root user"))
				return
			}
			cap, e := policy.grants.CapabilityOf(r.Context(), target, access.Users)
			if e != nil {
				userAdministrationProblem(w, r, e)
				return
			}
			if cap >= access.Admin {
				userAdministrationProblem(w, r, forbidden("cannot impersonate a Users-admin"))
				return
			}
			token, e := tokens.IssueImpersonationToken(r.Context(), a.RealUser.ID, target.ID, rbac.ImpersonationTokenLifetime)
			if e != nil {
				userAdministrationProblem(w, r, e)
				return
			}
			record(a.RealUser.ID, "impersonate.start", target.ID, map[string]any{"real_user_id": a.RealUser.ID, "effective_user_id": target.ID, "effective_username": target.Username})
			userAdministrationJSON(w, r, 200, map[string]string{"token": token})
		case "stop":
			header := r.Header.Get("Authorization")
			if len(header) < 7 {
				userAdministrationProblem(w, r, core.Error{Kind: core.Unauthorized})
				return
			}
			if e = tokens.Revoke(r.Context(), header[7:]); e != nil {
				userAdministrationProblem(w, r, e)
				return
			}
			record(a.RealUser.ID, "impersonate.stop", a.EffectiveUser.ID, map[string]any{"real_user_id": a.RealUser.ID, "effective_user_id": a.EffectiveUser.ID})
			w.WriteHeader(http.StatusNoContent)
		}
	})
	return newBorrowedHTTP(ctx, suppressHeadBodies(leaf))
}

type userAdministrationGrant struct {
	Feature    string `json:"feature"`
	Capability string `json:"capability"`
}

var userAdministrationGrantEntrySchema = serdejson.Schema{Name: "GrantEntry", Fields: []serdejson.Field{{Name: "feature", Kind: serdejson.String, Required: true}, {Name: "capability", Kind: serdejson.String, Required: true}}}
var userAdministrationGrantSchema = httpjson.Schema{Name: "UserGrantsReq", Fields: []httpjson.Field{{Name: "grants", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &userAdministrationGrantEntrySchema}}}}

func encodeUserAdministrationGrants(pairs []access.Grant) []userAdministrationGrant {
	out := make([]userAdministrationGrant, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, userAdministrationGrant{p.Feature.String(), p.Capability.String()})
	}
	return out
}
func dispatchUserAdministration(next http.Handler, owner *borrowedHTTP) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if route, ok := matchUserAdministration(r.URL.EscapedPath()); ok && owner != nil {
			telemetryrequest.SelectedRoute(r, route.template)
			owner.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func userAdministrationProblem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	userAdministrationJSON(w, r, status, p)
}
func userAdministrationJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	b, e := orderedjson.Marshal(v)
	if e != nil {
		userAdministrationProblem(w, r, core.Error{Kind: core.Internal, Detail: "encode response: " + e.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(b)
	}
}
