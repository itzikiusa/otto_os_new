package daemon

import (
	"encoding/json"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/httpjson"
	"otto/internal/mcp/caller"
	"otto/internal/orderedjson"
	"otto/internal/sessionnetwork"
	"otto/internal/state"
	"strconv"
	"strings"
	"unicode/utf8"
)

var networkProfileRoutes = []authRoute{
	{"/api/v1/workspaces/:id/network-profiles", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/network-profiles/:id", []string{"GET", "HEAD", "PUT"}},
}

// CRUD borrows existing profile/domain authorization and shared state. No SSH,
// listener, scheduler or native process starts here. The shared manual HTTP
// owner fences admission and joins accepted request IO before state retirement.
func mountNetworkProfiles(store *state.Store, policy authRoutePolicy, mount func([]authRoute, http.Handler), resolve func(*http.Request) (auth.Context, error)) {
	repo, roles := sessionnetwork.NewRepo(store), access.NewRoleChecker(store)
	inputSchema := sessionnetwork.InputSchema()
	updateSchema := httpjson.Schema{Name: "Update", Fields: []httpjson.Field{{Name: "version", Kind: httpjson.Int64, Required: true}}, Flatten: &inputSchema}
	mount(networkProfileRoutes, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, e := resolve(r)
		if e != nil {
			WriteProblem(w, e)
			return
		}
		if a.MCPOnly {
			WriteProblem(w, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
		human := caller.IsHuman(a)
		r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		if e = policy.managedWrite(r, a); e != nil {
			WriteProblem(w, e)
			return
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			WriteProblem(w, forbidden(detail))
			return
		}
		need := access.Edit
		if r.Method == http.MethodGet {
			need = access.View
		}
		if e = policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Connections, need, "requires connections:"+need.String()); e != nil {
			WriteProblem(w, e)
			return
		}
		parts := strings.Split(r.URL.EscapedPath(), "/")
		list := len(parts) == 6 && parts[3] == "workspaces"
		id, e := url.PathUnescape(parts[4])
		if e != nil || !utf8.ValidString(id) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
			return
		}
		var input sessionnetwork.ProfileInput
		var version int64
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			schema := inputSchema
			if r.Method == http.MethodPut {
				schema = updateSchema
			}
			fields, ok := httpjson.Decode(w, r, schema)
			if !ok {
				return
			}
			raw, _ := json.Marshal(fields)
			if e = json.Unmarshal(raw, &input); e != nil {
				WriteProblem(w, e)
				return
			}
			if r.Method == http.MethodPut {
				if e = json.Unmarshal(fields["version"], &version); e != nil {
					WriteProblem(w, e)
					return
				}
			}
		}
		check := func(workspace string, write bool) error {
			role := auth.Viewer
			capability := access.View
			if write {
				role = auth.Editor
				capability = access.Edit
			}
			if e := roles.Check(r.Context(), a.EffectiveUser, workspace, role); e != nil {
				return e
			}
			return policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Connections, capability, "Connections access required")
		}
		authorizeInput := func(workspace string) error {
			if e := input.Validate(); e != nil {
				return e
			}
			now := chronotime.Now()
			candidate := sessionnetwork.Profile{WorkspaceID: workspace, ProfileInput: input, Version: 1, CreatedBy: a.EffectiveUser.ID, CreatedAt: now, UpdatedAt: now}
			_, e := sessionnetwork.Authorize(r.Context(), store, a.EffectiveUser, candidate)
			return e
		}
		if list {
			write := r.Method == http.MethodPost
			if e = check(id, write); e != nil {
				WriteProblem(w, e)
				return
			}
			if write {
				if e = authorizeInput(id); e != nil {
					WriteProblem(w, e)
					return
				}
				profile, e := repo.Create(r.Context(), id, a.EffectiveUser.ID, input)
				if e != nil {
					WriteProblem(w, e)
					return
				}
				writeNetworkProfileJSON(w, r, profile)
				return
			}
			profiles, e := repo.List(r.Context(), id)
			if e != nil {
				WriteProblem(w, e)
				return
			}
			visible := make([]sessionnetwork.Profile, 0, len(profiles))
			for _, profile := range profiles {
				if _, e := sessionnetwork.Authorize(r.Context(), store, a.EffectiveUser, profile); e == nil {
					visible = append(visible, profile)
				}
			}
			writeNetworkProfileJSON(w, r, visible)
			return
		}
		profile, e := repo.Get(r.Context(), id)
		if e != nil {
			WriteProblem(w, e)
			return
		}
		if e = check(profile.WorkspaceID, r.Method == http.MethodPut); e != nil {
			WriteProblem(w, e)
			return
		}
		if _, e = sessionnetwork.Authorize(r.Context(), store, a.EffectiveUser, profile); e != nil {
			WriteProblem(w, e)
			return
		}
		if r.Method == http.MethodPut {
			if e = authorizeInput(profile.WorkspaceID); e != nil {
				WriteProblem(w, e)
				return
			}
			profile, e = repo.Update(r.Context(), id, input, version)
			if e != nil {
				WriteProblem(w, e)
				return
			}
		}
		writeNetworkProfileJSON(w, r, profile)
	}))
}

func writeNetworkProfileJSON(w http.ResponseWriter, r *http.Request, value any) {
	raw, e := orderedjson.Marshal(value)
	if e != nil {
		WriteProblem(w, e)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(raw)
	}
}
