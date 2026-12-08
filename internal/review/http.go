package review

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/findingsrepo"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/telemetryrequest"
	"otto/internal/usage/budget"
	"strconv"
	"strings"
	"unicode/utf8"
)

// HTTPOptions borrows services. The host owns request admission/body interruption
// and joins HTTP work before closing Runtime and its borrowed dependencies.
type HTTPOptions struct {
	Runtime    *Runtime
	Budget     *budget.Service
	PRServices PRServices
	Resolve    func(*http.Request) (auth.Context, error)
	Guard      func(*http.Request, auth.Context, string) error
}
type reviewHTTP struct {
	o      HTTPOptions
	roles  *access.RoleChecker
	grants *access.GrantsRepo
}

func NewHTTP(o HTTPOptions) (http.Handler, error) {
	if o.Runtime == nil || o.Runtime.ctx == nil || o.Budget == nil || o.Resolve == nil || o.Guard == nil {
		return nil, fmt.Errorf("review HTTP requires constructed actual runtime, budget service, authentication and host credential guard")
	}
	if e := o.PRServices.validate(); e != nil {
		return nil, e
	}
	return &reviewHTTP{o, access.NewRoleChecker(o.Runtime.o.Reviews.store), access.NewGrantsRepo(o.Runtime.o.Reviews.store)}, nil
}

type HTTPBinding struct{ Method, Pattern string }
type reviewRoute struct {
	HTTPBinding
	kind string
}

// All source Review handlers borrow concrete service authorities.
var reviewRoutes = []reviewRoute{
	{HTTPBinding{"POST", "/api/v1/pr-review-comments/{cid}/approve"}, "approve_comment"},
	{HTTPBinding{"POST", "/api/v1/pr-review-comments/{cid}/decline"}, "decline_comment"},
	{HTTPBinding{"POST", "/api/v1/repos/{id}/pr/draft"}, "draft_pr"},
	{HTTPBinding{"POST", "/api/v1/repos/{id}/draft-commit-message"}, "draft_commit"},
	{HTTPBinding{"GET", "/api/v1/reviews/{review_id}/merge-readiness"}, "merge_readiness"},
	{HTTPBinding{"GET", "/api/v1/repos/{id}/prs/{number}/readiness"}, "pr_readiness"},
	{HTTPBinding{"POST", "/api/v1/reviews/{review_id}/agents/{index}/retry"}, "agent_retry"},
	{HTTPBinding{"POST", "/api/v1/reviews/{review_id}/summarizer/retry"}, "summary_retry"},
	{HTTPBinding{"POST", "/api/v1/reviews/{review_id}/handoff"}, "handoff"},
	{HTTPBinding{"POST", "/api/v1/repos/{id}/prs/{number}/review"}, "pr_start"},
	{HTTPBinding{"POST", "/api/v1/reviews/{review_id}/agents/{index}/stop"}, "agent_stop"},
	{HTTPBinding{"POST", "/api/v1/repos/{id}/local-review"}, "local_start"},
	{HTTPBinding{"GET", "/api/v1/settings/pr-review"}, "config"}, {HTTPBinding{"PUT", "/api/v1/settings/pr-review"}, "config"},
	{HTTPBinding{"GET", "/api/v1/settings/pr-review/presets"}, "presets"}, {HTTPBinding{"PUT", "/api/v1/settings/pr-review/presets"}, "presets"},
	{HTTPBinding{"GET", "/api/v1/repos/{id}/review-config"}, "binding"}, {HTTPBinding{"PUT", "/api/v1/repos/{id}/review-config"}, "binding"}, {HTTPBinding{"DELETE", "/api/v1/repos/{id}/review-config"}, "binding"},
	{HTTPBinding{"GET", "/api/v1/reviews/{review_id}"}, "review"}, {HTTPBinding{"POST", "/api/v1/reviews/{review_id}/cancel"}, "cancel"},
	{HTTPBinding{"GET", "/api/v1/reviews/{review_id}/findings"}, "findings"}, {HTTPBinding{"POST", "/api/v1/reviews/{review_id}/findings/{fingerprint}/state"}, "finding_state"},
	{HTTPBinding{"GET", "/api/v1/repos/{id}/prs/{number}/review"}, "latest"}, {HTTPBinding{"GET", "/api/v1/repos/{id}/prs/{number}/reviews"}, "history"},
	{HTTPBinding{"GET", "/api/v1/repos/{id}/local-review"}, "latest"}, {HTTPBinding{"GET", "/api/v1/repos/{id}/local-reviews"}, "history"},
	{HTTPBinding{"PATCH", "/api/v1/pr-review-comments/{cid}"}, "edit_comment"},
}

func HTTPBindings() []HTTPBinding {
	out := make([]HTTPBinding, len(reviewRoutes))
	for i, route := range reviewRoutes {
		out[i] = route.HTTPBinding
	}
	return out
}
func reviewMatch(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	out := map[string]string{}
	for i, part := range want {
		if strings.HasPrefix(part, "{") {
			if got[i] == "" {
				return nil, false
			}
			key := strings.Trim(part, "{}")
			v, e := url.PathUnescape(got[i])
			if e != nil {
				return nil, false
			}
			out[key] = v
			if !utf8.ValidString(v) && out["_path_error"] == "" {
				out["_path_error"] = "Invalid URL: Invalid UTF-8 in `" + key + "`"
			}
		} else if part != got[i] {
			return nil, false
		}
	}
	return out, true
}
func (h *reviewHTTP) Handles(r *http.Request) bool {
	for _, route := range reviewRoutes {
		if _, ok := reviewMatch(route.Pattern, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}

type reviewHeadWriter struct{ http.ResponseWriter }

func (w reviewHeadWriter) Write(b []byte) (int, error) { return len(b), nil }
func reviewJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	raw, e := orderedjson.Marshal(value)
	if e != nil {
		status = 500
		raw = []byte(`{"code":"internal","message":"internal: JSON encoding failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func reviewProblem(w http.ResponseWriter, r *http.Request, e error) {
	status, value := core.AsProblem(e)
	reviewJSON(w, r, status, value)
}
func reviewHuman(a auth.Context) bool {
	return a.ManagedSessionID == nil && a.MCPSessionID == nil && !a.MCPOnly && a.Scope == nil
}
func (h *reviewHTTP) authorize(req *http.Request, pattern string) (auth.Context, error) {
	a, e := h.o.Resolve(req)
	if e != nil {
		return a, e
	}
	if a.EffectiveUser.ID == "" {
		return a, core.Error{Kind: core.Unauthorized}
	}
	if a.MCPOnly {
		return a, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"}
	}
	read := req.Method == "GET" || req.Method == "HEAD" || req.Method == "OPTIONS"
	human := reviewHuman(a)
	*req = *req.WithContext(auth.WithRequestCredential(req.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
	if e = h.o.Guard(req, a, pattern); e != nil {
		return a, e
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		return a, core.Error{Kind: core.Forbidden, Detail: detail}
	}
	need := access.Edit
	if read {
		need = access.View
	}
	return a, h.grants.CheckGlobal(req.Context(), a.EffectiveUser, access.Git, need, "requires git:"+need.String())
}
func (h *reviewHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = reviewHeadWriter{w}
	}
	allow := []string{}
	for _, route := range reviewRoutes {
		p, ok := reviewMatch(route.Pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, route.Pattern)
		allow = append(allow, route.Method)
		if route.Method == "GET" {
			allow = append(allow, "HEAD")
		}
		if r.Method != route.Method && !(r.Method == "HEAD" && route.Method == "GET") {
			continue
		}
		a, e := h.authorize(r, route.Pattern)
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		if p["_path_error"] != "" {
			httpjson.Text(w, 400, p["_path_error"])
			return
		}
		for _, key := range []string{"number", "index"} {
			if p[key] != "" {
				n, e := strconv.ParseUint(p[key], 10, 64)
				if e != nil {
					label := "u64"
					if key == "index" {
						label = "usize"
					}
					httpjson.Text(w, 400, "Invalid URL: Cannot parse `"+p[key]+"` to a `"+label+"`")
					return
				}
				p[key] = strconv.FormatUint(n, 10)
			}
		}
		h.handle(w, r, a, route.kind, p)
		return
	}
	if len(allow) > 0 {
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
		return
	}
	w.WriteHeader(404)
}
func reviewDecode[T any](w http.ResponseWriter, r *http.Request, schema serdejson.Schema) (T, bool) {
	var out T
	fields, ok := httpjson.Decode(w, r, schema)
	if !ok {
		return out, false
	}
	raw, e := json.Marshal(fields)
	if e == nil {
		e = json.Unmarshal(raw, &out)
	}
	if e != nil {
		reviewProblem(w, r, core.Error{Kind: core.Internal, Detail: "decode typed review request: " + e.Error()})
		return out, false
	}
	return out, true
}
func (h *reviewHTTP) repo(ctx context.Context, a auth.Context, id string, role auth.Role) (RepoRef, error) {
	repo, e := h.o.Runtime.gitHost.GetRepo(ctx, id)
	if e == nil {
		e = h.roles.Check(ctx, a.EffectiveUser, repo.WorkspaceID, role)
	}
	return repo, e
}
func (h *reviewHTTP) review(ctx context.Context, a auth.Context, id string, role auth.Role) (Review, RepoRef, error) {
	row, e := h.o.Runtime.o.Reviews.GetReview(ctx, id)
	if e != nil {
		return row, RepoRef{}, e
	}
	repo, e := h.repo(ctx, a, row.RepoID, role)
	return row, repo, e
}
func requireReviewRoot(r *http.Request, a auth.Context) error {
	if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
		return auth.RootRefusal(r.Context())
	}
	if !reviewHuman(a) {
		return core.Error{Kind: core.Forbidden, Detail: "a person signed in to Otto must do this — an agent session's, MCP or share credential cannot"}
	}
	return nil
}
func (h *reviewHTTP) handle(w http.ResponseWriter, r *http.Request, a auth.Context, kind string, p map[string]string) {
	ctx := r.Context()
	runtime := h.o.Runtime
	switch kind {
	case "draft_pr", "draft_commit":
		var body DraftPRRequest
		if kind == "draft_pr" {
			var ok bool
			body, ok = reviewDecode[DraftPRRequest](w, r, serdejson.Schema{Name: "DraftPrReq", Fields: []serdejson.Field{requiredString("base"), optionalString("head")}})
			if !ok {
				return
			}
		}
		repo, e := h.repo(ctx, a, p["id"], auth.Editor)
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		if kind == "draft_pr" {
			out, e := runtime.DraftPR(ctx, a.EffectiveUser, repo, body)
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
			reviewJSON(w, r, 200, out)
		} else {
			out, e := runtime.DraftCommit(ctx, a.EffectiveUser, repo)
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
			reviewJSON(w, r, 200, out)
		}

	case "merge_readiness", "pr_readiness":
		var repo RepoRef
		var review *Review
		var number uint64
		var e error
		if kind == "merge_readiness" {
			var row Review
			row, repo, e = h.review(ctx, a, p["review_id"], auth.Viewer)
			if e == nil {
				review = &row
				number = row.PRNumber
			}
		} else {
			repo, e = h.repo(ctx, a, p["id"], auth.Viewer)
			if e == nil {
				number, _ = strconv.ParseUint(p["number"], 10, 64)
				review, e = runtime.o.Reviews.LatestForPR(ctx, repo.ID, number)
			}
		}
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		out, e := runtime.ComputeReadiness(ctx, a, repo, number, review, h.o.PRServices)
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		if kind == "pr_readiness" {
			reviewJSON(w, r, 200, out)
			return
		}
		var total, unresolved, blocker uint64
		if out.Review != nil {
			total = out.Review.TotalFindings
			unresolved = out.Review.UnresolvedTotal
			blocker = out.Review.UnresolvedBlockerCount
		}
		reviewJSON(w, r, 200, struct {
			Unresolved uint64  `json:"unresolved_total"`
			Blocker    uint64  `json:"unresolved_blocker_count"`
			Total      uint64  `json:"total_findings"`
			Resolved   uint64  `json:"resolved_count"`
			CI         string  `json:"ci_status"`
			Approvals  uint64  `json:"approvals"`
			Mergeable  *bool   `json:"mergeable"`
			Conflicts  bool    `json:"conflicts"`
			Fresh      string  `json:"branch_freshness"`
			Unpushed   *uint64 `json:"unpushed"`
		}{unresolved, blocker, total, total - unresolved, out.CIStatus, out.Approvals, out.Mergeable, out.Conflicts, out.BranchFreshness, out.Unpushed})

	case "agent_retry", "summary_retry":
		if kind == "agent_retry" && !safeReviewComponent(p["review_id"]) {
			reviewProblem(w, r, core.Error{Kind: core.NotFound, Detail: "review"})
			return
		}
		if _, _, e := h.review(ctx, a, p["review_id"], auth.Editor); e != nil {
			reviewProblem(w, r, e)
			return
		}
		var row Review
		var e error
		if kind == "agent_retry" {
			index, _ := strconv.ParseUint(p["index"], 10, 64)
			row, e = runtime.RetryAgent(ctx, a, p["review_id"], index, h.o.Budget, h.o.PRServices)
		} else {
			row, e = runtime.RetrySummarizer(ctx, a, p["review_id"], h.o.Budget, h.o.PRServices)
		}
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		reviewJSON(w, r, 200, row)

	case "handoff":
		body, ok := reviewDecode[HandoffRequest](w, r, serdejson.Schema{Name: "HandoffReq", Fields: []serdejson.Field{requiredString("provider"), {Name: "comment_ids", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Nullable: true, Default: true}}})
		if !ok {
			return
		}
		if _, _, e := h.review(ctx, a, p["review_id"], auth.Editor); e != nil {
			reviewProblem(w, r, e)
			return
		}
		bearer := ""
		header := r.Header.Get("Authorization")
		if strings.HasPrefix(header, "Bearer ") || strings.HasPrefix(header, "bearer ") {
			bearer = header[7:]
		}
		row, e := runtime.Handoff(ctx, a.EffectiveUser, p["review_id"], body, bearer)
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		reviewJSON(w, r, 200, row)

	case "pr_start":
		fields, ok := httpjson.OptionalDecode(w, r, serdejson.Schema{Name: "StartReviewReq", Fields: []serdejson.Field{optionalString("issue_account_id"), optionalString("issue_key"), optionalString("context")}})
		if !ok {
			return
		}
		body := StartReviewRequest{IssueAccountID: httpjson.StringField(fields, "issue_account_id"), IssueKey: httpjson.StringField(fields, "issue_key"), Context: httpjson.StringField(fields, "context")}
		repo, e := h.repo(ctx, a, p["id"], auth.Editor)
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		number, _ := strconv.ParseUint(p["number"], 10, 64)
		row, e := runtime.StartPRReview(ctx, a, repo, number, body, h.o.Budget, h.o.PRServices)
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		reviewJSON(w, r, 200, row)

	case "agent_stop":
		if _, _, e := h.review(ctx, a, p["review_id"], auth.Editor); e != nil {
			reviewProblem(w, r, e)
			return
		}
		index, _ := strconv.ParseUint(p["index"], 10, 64)
		row, e := runtime.StopAgent(ctx, p["review_id"], index)
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		reviewJSON(w, r, 202, row)
	case "local_start":
		body, ok := reviewDecode[struct {
			Base string `json:"base"`
		}](w, r, serdejson.Schema{Name: "LocalReviewReq", Fields: []serdejson.Field{requiredString("base")}})
		if !ok {
			return
		}
		repo, e := h.repo(ctx, a, p["id"], auth.Editor)
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		row, e := runtime.StartLocalReview(ctx, repo, body.Base, h.o.Budget)
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		reviewJSON(w, r, 200, row)
	case "config":
		if r.Method == "GET" || r.Method == "HEAD" {
			reviewJSON(w, r, 200, runtime.LoadConfig(ctx))
			return
		}
		cfg, ok := reviewDecode[Config](w, r, configSchema)
		if !ok {
			return
		}
		if e := requireReviewRoot(r, a); e != nil {
			reviewProblem(w, r, e)
			return
		}
		raw, e := orderedjson.Marshal(cfg)
		if e == nil {
			e = runtime.o.Settings.Put(ctx, "pr_review", raw)
		}
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		reviewJSON(w, r, 200, cfg)
	case "presets":
		if r.Method == "GET" || r.Method == "HEAD" {
			reviewJSON(w, r, 200, runtime.LoadPresets(ctx))
			return
		}
		raw, ok := httpjson.DecodeField(w, r, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &presetSchema}})
		if !ok {
			return
		}
		var values []ConfigPreset
		if e := json.Unmarshal(raw, &values); e != nil {
			reviewProblem(w, r, e)
			return
		}
		if e := requireReviewRoot(r, a); e != nil {
			reviewProblem(w, r, e)
			return
		}
		seen := map[string]bool{}
		for _, v := range values {
			if trim(v.ID) == "" {
				reviewProblem(w, r, core.Error{Kind: core.Invalid, Detail: "preset id must not be empty"})
				return
			}
			if seen[v.ID] {
				reviewProblem(w, r, core.Error{Kind: core.Invalid, Detail: "duplicate preset id: " + v.ID})
				return
			}
			seen[v.ID] = true
		}
		raw, e := orderedjson.Marshal(values)
		if e == nil {
			e = runtime.o.Settings.Put(ctx, "pr_review_presets", raw)
		}
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		reviewJSON(w, r, 200, values)
	case "binding":
		var body RepoBinding
		if r.Method == "PUT" {
			value, ok := reviewDecode[RepoBinding](w, r, bindingSchema)
			if !ok {
				return
			}
			body = value
		}
		role := auth.Viewer
		if r.Method != "GET" && r.Method != "HEAD" {
			role = auth.Editor
		}
		if _, e := h.repo(ctx, a, p["id"], role); e != nil {
			reviewProblem(w, r, e)
			return
		}
		if r.Method == "PUT" {
			if body.Config == nil && body.PresetID == nil {
				reviewProblem(w, r, core.Error{Kind: core.Invalid, Detail: "binding needs a preset_id or an inline config (DELETE to revert to global)"})
				return
			}
			if body.Config == nil && body.PresetID != nil {
				found := false
				for _, preset := range runtime.LoadPresets(ctx) {
					if preset.ID == *body.PresetID {
						found = true
						break
					}
				}
				if !found {
					reviewProblem(w, r, core.Error{Kind: core.Invalid, Detail: "unknown preset id: " + *body.PresetID})
					return
				}
			}
			raw, e := orderedjson.Marshal(body)
			if e == nil {
				e = runtime.o.Settings.Put(ctx, RepoReviewBindingKey(p["id"]), raw)
			}
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
		}
		if r.Method == "DELETE" {
			if e := runtime.o.Settings.Delete(ctx, RepoReviewBindingKey(p["id"])); e != nil {
				reviewProblem(w, r, e)
				return
			}
		}
		reviewJSON(w, r, 200, runtime.bindingResponse(ctx, p["id"]))
	case "review", "cancel", "findings", "finding_state":
		var state struct {
			State        string
			FixSessionID *string `json:"fix_session_id"`
		}
		if kind == "finding_state" {
			value, ok := reviewDecode[struct {
				State        string
				FixSessionID *string `json:"fix_session_id"`
			}](w, r, serdejson.Schema{Name: "SetFindingStateReq", Fields: []serdejson.Field{requiredString("state"), optionalString("fix_session_id")}})
			if !ok {
				return
			}
			state = value
		}
		role := auth.Viewer
		if kind == "cancel" || kind == "finding_state" {
			role = auth.Editor
		}
		row, _, e := h.review(ctx, a, p["review_id"], role)
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		switch kind {
		case "draft_pr", "draft_commit":
			var body DraftPRRequest
			if kind == "draft_pr" {
				var ok bool
				body, ok = reviewDecode[DraftPRRequest](w, r, serdejson.Schema{Name: "DraftPrReq", Fields: []serdejson.Field{requiredString("base"), optionalString("head")}})
				if !ok {
					return
				}
			}
			repo, e := h.repo(ctx, a, p["id"], auth.Editor)
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
			if kind == "draft_pr" {
				out, e := runtime.DraftPR(ctx, a.EffectiveUser, repo, body)
				if e != nil {
					reviewProblem(w, r, e)
					return
				}
				reviewJSON(w, r, 200, out)
			} else {
				out, e := runtime.DraftCommit(ctx, a.EffectiveUser, repo)
				if e != nil {
					reviewProblem(w, r, e)
					return
				}
				reviewJSON(w, r, 200, out)
			}

		case "merge_readiness", "pr_readiness":
			var repo RepoRef
			var review *Review
			var number uint64
			var e error
			if kind == "merge_readiness" {
				var row Review
				row, repo, e = h.review(ctx, a, p["review_id"], auth.Viewer)
				if e == nil {
					review = &row
					number = row.PRNumber
				}
			} else {
				repo, e = h.repo(ctx, a, p["id"], auth.Viewer)
				if e == nil {
					number, _ = strconv.ParseUint(p["number"], 10, 64)
					review, e = runtime.o.Reviews.LatestForPR(ctx, repo.ID, number)
				}
			}
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
			out, e := runtime.ComputeReadiness(ctx, a, repo, number, review, h.o.PRServices)
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
			if kind == "pr_readiness" {
				reviewJSON(w, r, 200, out)
				return
			}
			var total, unresolved, blocker uint64
			if out.Review != nil {
				total = out.Review.TotalFindings
				unresolved = out.Review.UnresolvedTotal
				blocker = out.Review.UnresolvedBlockerCount
			}
			reviewJSON(w, r, 200, struct {
				Unresolved uint64  `json:"unresolved_total"`
				Blocker    uint64  `json:"unresolved_blocker_count"`
				Total      uint64  `json:"total_findings"`
				Resolved   uint64  `json:"resolved_count"`
				CI         string  `json:"ci_status"`
				Approvals  uint64  `json:"approvals"`
				Mergeable  *bool   `json:"mergeable"`
				Conflicts  bool    `json:"conflicts"`
				Fresh      string  `json:"branch_freshness"`
				Unpushed   *uint64 `json:"unpushed"`
			}{unresolved, blocker, total, total - unresolved, out.CIStatus, out.Approvals, out.Mergeable, out.Conflicts, out.BranchFreshness, out.Unpushed})

		case "agent_retry", "summary_retry":
			if kind == "agent_retry" && !safeReviewComponent(p["review_id"]) {
				reviewProblem(w, r, core.Error{Kind: core.NotFound, Detail: "review"})
				return
			}
			if _, _, e := h.review(ctx, a, p["review_id"], auth.Editor); e != nil {
				reviewProblem(w, r, e)
				return
			}
			var row Review
			var e error
			if kind == "agent_retry" {
				index, _ := strconv.ParseUint(p["index"], 10, 64)
				row, e = runtime.RetryAgent(ctx, a, p["review_id"], index, h.o.Budget, h.o.PRServices)
			} else {
				row, e = runtime.RetrySummarizer(ctx, a, p["review_id"], h.o.Budget, h.o.PRServices)
			}
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
			reviewJSON(w, r, 200, row)

		case "handoff":
			body, ok := reviewDecode[HandoffRequest](w, r, serdejson.Schema{Name: "HandoffReq", Fields: []serdejson.Field{requiredString("provider"), {Name: "comment_ids", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Nullable: true, Default: true}}})
			if !ok {
				return
			}
			if _, _, e := h.review(ctx, a, p["review_id"], auth.Editor); e != nil {
				reviewProblem(w, r, e)
				return
			}
			bearer := ""
			header := r.Header.Get("Authorization")
			if strings.HasPrefix(header, "Bearer ") || strings.HasPrefix(header, "bearer ") {
				bearer = header[7:]
			}
			row, e := runtime.Handoff(ctx, a.EffectiveUser, p["review_id"], body, bearer)
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
			reviewJSON(w, r, 200, row)

		case "pr_start":
			fields, ok := httpjson.OptionalDecode(w, r, serdejson.Schema{Name: "StartReviewReq", Fields: []serdejson.Field{optionalString("issue_account_id"), optionalString("issue_key"), optionalString("context")}})
			if !ok {
				return
			}
			body := StartReviewRequest{IssueAccountID: httpjson.StringField(fields, "issue_account_id"), IssueKey: httpjson.StringField(fields, "issue_key"), Context: httpjson.StringField(fields, "context")}
			repo, e := h.repo(ctx, a, p["id"], auth.Editor)
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
			number, _ := strconv.ParseUint(p["number"], 10, 64)
			row, e := runtime.StartPRReview(ctx, a, repo, number, body, h.o.Budget, h.o.PRServices)
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
			reviewJSON(w, r, 200, row)

		case "review":
			reviewJSON(w, r, 200, row)
		case "cancel":
			if row.Status != ReviewRunning {
				reviewProblem(w, r, core.Error{Kind: core.Conflict, Detail: "review is " + string(row.Status) + " — only a running review can be cancelled"})
				return
			}
			if e = runtime.Cancel(ctx, row.ID); e == nil {
				row, e = runtime.o.Reviews.GetReview(ctx, row.ID)
			}
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
			reviewJSON(w, r, 200, row)
		case "findings":
			values, e := runtime.o.Findings.ListFullForReview(ctx, row.ID)
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
			reviewJSON(w, r, 200, values)
		case "finding_state":
			parsed, ok := findingsrepo.ParseState(state.State)
			if !ok {
				reviewProblem(w, r, core.Error{Kind: core.Invalid, Detail: "unknown finding state: " + state.State})
				return
			}
			value, e := runtime.o.Findings.SetState(ctx, row.ID, p["fingerprint"], parsed, state.FixSessionID)
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
			reviewJSON(w, r, 200, value)
		}
	case "latest", "history":
		if _, e := h.repo(ctx, a, p["id"], auth.Viewer); e != nil {
			reviewProblem(w, r, e)
			return
		}
		number, _ := strconv.ParseUint(p["number"], 10, 64)
		if kind == "history" {
			rows, e := runtime.o.Reviews.ListForPR(ctx, p["id"], int64(number))
			if e != nil {
				reviewProblem(w, r, e)
				return
			}
			reviewJSON(w, r, 200, rows)
			return
		}
		row, e := runtime.o.Reviews.LatestForPR(ctx, p["id"], number)
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		if row == nil {
			detail := "no review for this PR"
			if p["number"] == "" {
				detail = "no local review for this repo"
			}
			reviewProblem(w, r, core.Error{Kind: core.NotFound, Detail: detail})
			return
		}
		reviewJSON(w, r, 200, row)
	case "approve_comment", "decline_comment":
		// These source actions are bodyless. Resolve the actual comment's
		// workspace before disposition or external publication.
		comment, e := runtime.o.Reviews.GetComment(ctx, p["cid"])
		if e == nil {
			_, _, e = h.review(ctx, a, comment.ReviewID, auth.Editor)
		}
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		var updated Comment
		if kind == "approve_comment" {
			updated, e = runtime.ApproveComment(ctx, a, comment.ID, h.o.PRServices)
		} else {
			updated, e = runtime.DeclineComment(ctx, comment.ID)
		}
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		reviewJSON(w, r, 200, updated)
	case "edit_comment":
		h.editComment(w, r, a, p["cid"])
	}
}

var presetSchema = serdejson.Schema{Name: "ReviewConfigPreset", Fields: []serdejson.Field{requiredString("id"), requiredString("name"), {Name: "config", Kind: serdejson.Struct, Schema: &configSchema, Required: true}}}
var bindingSchema = serdejson.Schema{Name: "RepoReviewBinding", Fields: []serdejson.Field{optionalString("preset_id"), {Name: "config", Kind: serdejson.Struct, Schema: &configSchema, Nullable: true, Default: true}}}

type RepoConfigResponse struct {
	Scope      string  `json:"scope"`
	PresetID   *string `json:"preset_id"`
	PresetName *string `json:"preset_name"`
	Config     Config  `json:"config"`
}

func (r *Runtime) bindingResponse(ctx context.Context, id string) RepoConfigResponse {
	if binding := r.LoadRepoBinding(ctx, id); binding != nil {
		if binding.Config != nil {
			return RepoConfigResponse{Scope: "custom", Config: *binding.Config}
		}
		if binding.PresetID != nil {
			for _, p := range r.LoadPresets(ctx) {
				if p.ID == *binding.PresetID {
					return RepoConfigResponse{Scope: "preset", PresetID: &p.ID, PresetName: &p.Name, Config: p.Config}
				}
			}
			return RepoConfigResponse{Scope: "preset", PresetID: binding.PresetID, Config: r.LoadConfig(ctx)}
		}
	}
	return RepoConfigResponse{Scope: "global", Config: r.LoadConfig(ctx)}
}
func (h *reviewHTTP) editComment(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	body, ok := reviewDecode[struct {
		Body         *string `json:"body"`
		RestoreDraft bool    `json:"restore_draft"`
		MarkPosted   bool    `json:"mark_posted"`
	}](w, r, serdejson.Schema{Name: "EditReviewCommentReq", Fields: []serdejson.Field{optionalString("body"), {Name: "restore_draft", Kind: serdejson.Bool, Default: true}, {Name: "mark_posted", Kind: serdejson.Bool, Default: true}}})
	if !ok {
		return
	}
	ctx := r.Context()
	store := h.o.Runtime.o.Reviews
	comment, e := store.GetComment(ctx, id)
	if e == nil {
		_, _, e = h.review(ctx, a, comment.ReviewID, auth.Editor)
	}
	if e != nil {
		reviewProblem(w, r, e)
		return
	}
	if body.MarkPosted {
		if body.Body != nil || body.RestoreDraft {
			reviewProblem(w, r, core.Error{Kind: core.Invalid, Detail: "`mark_posted` stands alone — no `body` / `restore_draft`"})
			return
		}
		claimed := false
		if comment.State == CommentApproved && !comment.Posted {
			claimed, e = store.ClaimCommentPost(ctx, id)
		}
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		if !claimed {
			reviewProblem(w, r, core.Error{Kind: core.Conflict, Detail: "only an approved, unposted comment can be marked posted"})
			return
		}
		value, e := store.GetComment(ctx, id)
		if e != nil {
			reviewProblem(w, r, e)
			return
		}
		reviewJSON(w, r, 200, value)
		return
	}
	if body.Body != nil {
		v := trim(*body.Body)
		body.Body = &v
		if v == "" {
			reviewProblem(w, r, core.Error{Kind: core.Invalid, Detail: "comment body cannot be empty"})
			return
		}
	}
	if body.Body == nil && !body.RestoreDraft {
		reviewProblem(w, r, core.Error{Kind: core.Invalid, Detail: "nothing to change — send `body` and/or `restore_draft`"})
		return
	}
	value, e := store.EditUnpostedComment(ctx, id, body.Body, body.RestoreDraft)
	if e != nil {
		reviewProblem(w, r, e)
		return
	}
	if value == nil {
		reviewProblem(w, r, core.Error{Kind: core.Conflict, Detail: "only an unposted draft can be edited, and only a declined comment restored"})
		return
	}
	reviewJSON(w, r, 200, value)
}
