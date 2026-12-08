package githttp

import (
	"context"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"strconv"
	"strings"
	"time"
)

// ProofHost is supplied by a real proof service. A linked proof request cannot
// silently bypass its gate when that host has not been composed.
type ProofHost = gitservice.PRProofHost

func (h *Handler) registerProviders() {
	h.add("GET", "/repos/{id}/prs/{number}/diff", h.prDiffHTTP)
	h.add("POST", "/git/accounts/test", h.testDraftAccount)
	h.add("POST", "/git/accounts/{id}/test", h.testAccount)
	h.add("GET", "/git/accounts/{id}/remote-repos", h.remoteRepos)
	h.add("GET", "/repos/{id}/collaborators", h.collaborators)
	for _, entry := range []struct{ method, suffix string }{{"GET", ""}, {"POST", ""}, {"GET", "/{number}"}, {"PATCH", "/{number}"}, {"POST", "/{number}/comments"}, {"PATCH", "/{number}/comments/{cid}"}, {"DELETE", "/{number}/comments/{cid}"}, {"POST", "/{number}/comments/{cid}/resolve"}, {"PUT", "/{number}/comments/{cid}/reactions/{key}"}, {"DELETE", "/{number}/comments/{cid}/reactions/{key}"}, {"POST", "/{number}/approve"}, {"DELETE", "/{number}/approve"}, {"POST", "/{number}/merge"}, {"POST", "/{number}/decline"}, {"POST", "/{number}/request-changes"}, {"DELETE", "/{number}/request-changes"}, {"GET", "/{number}/commits"}, {"GET", "/{number}/checks"}, {"PUT", "/{number}/reviewers"}} {
		h.add(entry.method, "/repos/{id}/prs"+entry.suffix, h.prHTTP)
	}
}
func (h *Handler) makeProvider(account gitservice.Account) (gitservice.GitProvider, error) {
	return gitservice.MakeAccountProvider(account, h.o.Secrets, h.o.ProviderFactory)
}
func (h *Handler) providerWithToken(account gitservice.Account, token string) (gitservice.GitProvider, error) {
	if h.o.ProviderFactory != nil {
		return h.o.ProviderFactory(account, token)
	}
	return gitservice.MakeProvider(account, token)
}
func (h *Handler) ownedAccount(ctx context.Context, a auth.Context, id string) (gitservice.Account, error) {
	account, err := h.o.Store.GetAccount(ctx, id)
	if err == nil {
		err = auth.AuthorizeOwner(account, a.EffectiveUser)
	}
	return account, err
}
func (h *Handler) providerContext(ctx context.Context, a auth.Context, repo gitservice.Repo) (gitservice.GitProvider, gitservice.RemoteRef, string, error) {
	return gitservice.ResolveProviderContext(ctx, a, repo, gitservice.ProviderContextOptions{
		Store: h.o.Store, Secrets: h.o.Secrets, RefreshRemote: h.refreshRemote, ProviderFactory: h.o.ProviderFactory,
		CanEditWorkspace: func(ctx context.Context, a auth.Context, workspace string) error {
			return h.o.Policy.Workspace(ctx, a, workspace, auth.Editor)
		},
	})
}
func tokenResult(provider gitservice.GitProvider, ctx context.Context) gitservice.GitAccountTestResponse {
	check, err := provider.VerifyToken(ctx)
	result := gitservice.GitAccountTestResponse{Scopes: []string{}}
	if err != nil {
		message := err.Error()
		result.Error = &message
	} else {
		result.OK = true
		result.Login = &check.Login
		result.Scopes = check.Scopes
		if result.Scopes == nil {
			result.Scopes = []string{}
		}
	}
	return result
}
func (h *Handler) testAccount(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	account, err := h.ownedAccount(r.Context(), a, p["id"])
	if err != nil {
		problem(w, r, err)
		return
	}
	provider, err := h.makeProvider(account)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, tokenResult(provider, r.Context()))
}
func (h *Handler) testDraftAccount(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	type req struct {
		Provider, Username, Token *string
		APIBaseURL                *string `json:"api_base_url"`
	}
	optional := providerField
	optional.Required = false
	optional.Nullable = true
	value, ok := decode[req](w, r, httpjson.Schema{Name: "TestGitAccountReq", Fields: []httpjson.Field{optional, stringField("username", false), stringField("token", false), stringField("api_base_url", false)}})
	if !ok {
		return
	}
	if value.Provider == nil {
		problem(w, r, invalid("provider is required"))
		return
	}
	if value.Token == nil || strings.TrimSpace(*value.Token) == "" {
		problem(w, r, invalid("token is required"))
		return
	}
	if value.APIBaseURL != nil && strings.TrimSpace(*value.APIBaseURL) != "" {
		if err := checkAPIBase(r.Context(), *value.APIBaseURL); err != nil {
			problem(w, r, err)
			return
		}
	}
	if value.APIBaseURL != nil && strings.TrimSpace(*value.APIBaseURL) == "" {
		value.APIBaseURL = nil
	}
	account := gitservice.Account{Provider: *value.Provider, APIBaseURL: value.APIBaseURL}
	if value.Username != nil {
		account.Username = *value.Username
	}
	provider, err := h.providerWithToken(account, *value.Token)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, tokenResult(provider, r.Context()))
}
func (h *Handler) remoteRepos(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	account, err := h.ownedAccount(r.Context(), a, p["id"])
	if err != nil {
		problem(w, r, err)
		return
	}
	if account.Namespace == nil || *account.Namespace == "" {
		problem(w, r, invalid("set a namespace on this account first"))
		return
	}
	query, err := parseQuery(r)
	if err != nil {
		httpjson.Text(w, 400, err.Error())
		return
	}
	provider, err := h.makeProvider(account)
	if err != nil {
		problem(w, r, err)
		return
	}
	items, err := provider.ListRepos(r.Context(), *account.Namespace, blankOption(query.Get("q")))
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, items)
}

type collaboratorSlot struct {
	at    time.Time
	items []gitservice.Collaborator
	size  int
}

func asciiFold(value string) string {
	b := []byte(value)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func (h *Handler) collaborators(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	repo, _, ok := h.repo(w, r, a, p["id"], auth.Viewer)
	if !ok {
		return
	}
	repo, err := h.refreshRemote(r.Context(), repo)
	if err != nil {
		problem(w, r, err)
		return
	}
	query, err := parseQuery(r)
	if err != nil {
		httpjson.Text(w, 400, err.Error())
		return
	}
	var all []gitservice.Collaborator
	key := ""
	if repo.GitAccountID != nil {
		account, err := h.ownedAccount(r.Context(), a, *repo.GitAccountID)
		if err != nil {
			problem(w, r, err)
			return
		}
		key = repo.ID + "\x1f" + account.ID
		h.mu.Lock()
		slot, exists := h.collaboratorsMemo[key]
		if exists && time.Since(slot.at) < 30*time.Second {
			all = slot.items
		}
		h.mu.Unlock()
	}
	if all == nil {
		provider, remote, account, err := h.providerContext(r.Context(), a, repo)
		if err != nil {
			problem(w, r, err)
			return
		}
		all, err = provider.ListCollaborators(r.Context(), remote, "")
		if err != nil {
			problem(w, r, err)
			return
		}
		if all == nil {
			all = []gitservice.Collaborator{}
		}
		key = repo.ID + "\x1f" + account
		size := len(key)
		for _, item := range all {
			size += len(item.Name) + len(item.DisplayName) + 32
		}
		if size <= 1<<20 {
			h.mu.Lock()
			delete(h.collaboratorsMemo, key)
			total := 0
			for k, slot := range h.collaboratorsMemo {
				if time.Since(slot.at) >= 30*time.Second {
					delete(h.collaboratorsMemo, k)
				} else {
					total += slot.size
				}
			}
			for len(h.collaboratorsMemo) > 0 && (len(h.collaboratorsMemo) >= 128 || total+size > 4<<20) {
				oldest := ""
				var at time.Time
				for k, slot := range h.collaboratorsMemo {
					if oldest == "" || slot.at.Before(at) {
						oldest = k
						at = slot.at
					}
				}
				total -= h.collaboratorsMemo[oldest].size
				delete(h.collaboratorsMemo, oldest)
			}
			h.collaboratorsMemo[key] = collaboratorSlot{time.Now(), all, size}
			h.mu.Unlock()
		}
	}
	needle := asciiFold(query.Get("q"))
	filtered := []gitservice.Collaborator{}
	for _, item := range all {
		if strings.Contains(asciiFold(item.Name), needle) || strings.Contains(asciiFold(item.DisplayName), needle) {
			filtered = append(filtered, item)
		}
	}
	writeJSON(w, r, 200, filtered)
}
func (h *Handler) prHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	var number uint64
	var err error
	if p["number"] != "" {
		number, err = strconv.ParseUint(p["number"], 10, 64)
		if err != nil {
			httpjson.Text(w, 400, "Invalid URL: Cannot parse `number`: invalid digit found in string")
			return
		}
	}
	body, ok := extractPRBody(w, r, p)
	if !ok {
		return
	}
	role := auth.Viewer
	if r.Method != "GET" && r.Method != "HEAD" {
		role = auth.Editor
	}
	repo, _, ok := h.repo(w, r, a, p["id"], role)
	if !ok {
		return
	}
	if role == auth.Editor {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 180*time.Second)
		stop := context.AfterFunc(h.lifecycle, cancel)
		defer func() { stop(); cancel() }()
		r = r.WithContext(ctx)
	}

	// Decode and proof-check creation before loading a provider credential.
	if p["number"] == "" && r.Method == "POST" {
		h.createPR(w, r, a, repo, *body.Create)
		return
	}
	if p["number"] == "" {
		h.prList(w, r, a, repo)
		return
	}
	if r.Method == "PUT" && strings.HasSuffix(r.URL.Path, "/reviewers") {
		if _, _, normErr := normalizeReviewerEdit(body.Reviewers.Add, body.Reviewers.Remove); normErr != nil {
			problem(w, r, normErr)
			return
		}
	}
	if r.Method == "PATCH" && p["cid"] != "" && !strings.HasSuffix(r.URL.Path, "/resolve") {
		if strings.TrimSpace(body.EditComment.Body) == "" {
			problem(w, r, invalid("comment body must not be empty"))
			return
		}
	}
	if r.Method == "GET" && (strings.HasSuffix(r.URL.Path, "/checks") || !strings.HasSuffix(r.URL.Path, "/commits")) {
		if _, ok := prFreshQuery(w, r); !ok {
			return
		}
	}
	provider, remote, _, err := h.providerContext(r.Context(), a, repo)
	if err != nil {
		problem(w, r, err)
		return
	}
	var result any
	status := 204
	ctx := r.Context()
	if strings.HasSuffix(r.URL.Path, "/checks") {
		fresh, ok := prFreshQuery(w, r)
		if !ok {
			return
		}
		if fresh {
			if inv, ok := provider.(gitservice.RepoReadInvalidator); ok {
				inv.InvalidateRepoReads(remote)
			}
		}
		ci := provider.CIStatus(ctx, remote, number)
		checks, e := provider.ListChecks(ctx, remote, number)
		err = e
		if checks == nil {
			checks = []gitservice.PrCheck{}
		}
		result = map[string]any{"ci": ci, "checks": checks}
		status = 200
	} else if strings.HasSuffix(r.URL.Path, "/commits") {
		result, err = provider.ListPRCommits(ctx, remote, number)
		status = 200
	} else if strings.HasSuffix(r.URL.Path, "/reviewers") {
		add, remove, normErr := normalizeReviewerEdit(body.Reviewers.Add, body.Reviewers.Remove)
		if normErr != nil {
			problem(w, r, normErr)
			return
		}
		editor, ok := provider.(gitservice.PRReviewerEditor)
		if !ok {
			problem(w, r, core.Error{Kind: core.Conflict, Detail: "editing reviewers is not supported for this provider"})
			return
		}
		err = editor.SetReviewers(ctx, remote, number, add, remove)
		if err == nil {
			if inv, ok := provider.(gitservice.RepoReadInvalidator); ok {
				inv.InvalidateRepoReads(remote)
			}
		}
	} else if strings.HasSuffix(r.URL.Path, "/resolve") {
		value := *body.Resolve
		err = provider.ResolvePRThread(ctx, remote, number, p["cid"], value.Resolved)
		if err == nil {
			if inv, ok := provider.(gitservice.RepoReadInvalidator); ok {
				inv.InvalidateRepoReads(remote)
			}
		}
	} else if p["key"] != "" {
		if keyErr := gitservice.ValidateReactionKey(p["key"]); keyErr != nil {
			problem(w, r, keyErr)
			return
		}
		reactor, ok := provider.(gitservice.PRCommentReactor)
		if !ok {
			problem(w, r, core.Error{Kind: core.Conflict, Detail: "comment reactions are not supported for this provider"})
			return
		}
		result, err = reactor.SetCommentReaction(ctx, remote, number, p["cid"], p["key"], r.Method == "PUT")
		status = 200
		if err == nil {
			if inv, ok := provider.(gitservice.RepoReadInvalidator); ok {
				inv.InvalidateRepoReads(remote)
			}
		}
	} else if p["cid"] != "" && r.Method == "PATCH" {
		editor, ok := provider.(gitservice.PRCommentEditor)
		if !ok {
			problem(w, r, core.Error{Kind: core.Conflict, Detail: "editing comments is not supported for this provider"})
			return
		}
		result, err = editor.EditComment(ctx, remote, number, p["cid"], body.EditComment.Body)
		status = 200
		if err == nil {
			if inv, ok := provider.(gitservice.RepoReadInvalidator); ok {
				inv.InvalidateRepoReads(remote)
			}
		}
	} else if p["cid"] != "" && r.Method == "DELETE" {
		editor, ok := provider.(gitservice.PRCommentEditor)
		if !ok {
			problem(w, r, core.Error{Kind: core.Conflict, Detail: "deleting comments is not supported for this provider"})
			return
		}
		err = editor.DeleteComment(ctx, remote, number, p["cid"])
		if err == nil {
			if inv, ok := provider.(gitservice.RepoReadInvalidator); ok {
				inv.InvalidateRepoReads(remote)
			}
		}
	} else if strings.HasSuffix(r.URL.Path, "/comments") {
		value := *body.Comment
		if strings.TrimSpace(value.Body) == "" {
			problem(w, r, invalid("comment body must not be empty"))
			return
		}
		result, err = provider.Comment(ctx, remote, number, value)
		status = 200
	} else if strings.HasSuffix(r.URL.Path, "/approve") {
		if r.Method == "DELETE" {
			wd, ok := provider.(gitservice.PRReviewWithdrawer)
			if !ok {
				problem(w, r, core.Error{Kind: core.Conflict, Detail: "withdrawing approval is not supported for this provider"})
				return
			}
			err = wd.Unapprove(ctx, remote, number)
		} else {
			err = provider.Approve(ctx, remote, number)
		}
		if err == nil {
			if inv, ok := provider.(gitservice.RepoReadInvalidator); ok {
				inv.InvalidateRepoReads(remote)
			}
		}
	} else if strings.HasSuffix(r.URL.Path, "/decline") {
		err = provider.Decline(ctx, remote, number)
	} else if strings.HasSuffix(r.URL.Path, "/request-changes") {
		if r.Method == "DELETE" {
			wd, ok := provider.(gitservice.PRReviewWithdrawer)
			if !ok {
				problem(w, r, core.Error{Kind: core.Conflict, Detail: "withdrawing change requests is not supported for this provider"})
				return
			}
			err = wd.WithdrawRequestChanges(ctx, remote, number)
		} else {
			value := *body.Changes
			err = provider.RequestChanges(ctx, remote, number, value.Body)
		}
		if err == nil {
			if inv, ok := provider.(gitservice.RepoReadInvalidator); ok {
				inv.InvalidateRepoReads(remote)
			}
		}
	} else if strings.HasSuffix(r.URL.Path, "/merge") {
		value := *body.Merge
		if value.Strategy == "" {
			value.Strategy = "merge"
		}
		if value.ExpectedHeadSHA != nil {
			value.ExpectedHeadSHA = trimOption(*value.ExpectedHeadSHA)
		}
		err = provider.MergePinned(ctx, remote, number, value.Strategy, value.DeleteSourceBranch, value.ExpectedHeadSHA)
		if err == nil {
			if inv, ok := provider.(gitservice.RepoReadInvalidator); ok {
				inv.InvalidateRepoReads(remote)
			}
		}
	} else if r.Method == "PATCH" {
		value := *body.Update
		err = provider.UpdatePR(ctx, remote, number, value)
	} else {
		fresh, ok := prFreshQuery(w, r)
		if !ok {
			return
		}
		if fresh {
			if inv, ok := provider.(gitservice.RepoReadInvalidator); ok {
				inv.InvalidateRepoReads(remote)
			}
		}
		detail, getErr := provider.GetPR(ctx, remote, number)
		err = getErr
		if err == nil && h.o.Policy.Workspace(ctx, a, repo.WorkspaceID, auth.Editor) != nil {
			clampCommentCanReactFalse(detail.Comments)
		}
		result = detail
		status = 200
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	if status == 204 {
		w.WriteHeader(204)
	} else {
		writeJSON(w, r, status, result)
	}
}
func commentSchema() httpjson.Schema {
	return httpjson.Schema{Name: "NewPrCommentReq", Fields: []httpjson.Field{stringField("body", true), stringField("path", false), {Name: "line", Kind: httpjson.Uint32, Nullable: true}, stringField("in_reply_to", false), {Name: "side", Kind: httpjson.Enum, Nullable: true, Default: true, Variants: []string{"old", "new"}}, {Name: "old_line", Kind: httpjson.Uint32, Nullable: true, Default: true}, {Name: "commit_id", Kind: httpjson.String, Nullable: true, Default: true}}}
}
func (h *Handler) createPR(w http.ResponseWriter, r *http.Request, a auth.Context, repo gitservice.Repo, value gitservice.CreatePrRequest) {
	created, err := gitservice.CreatePRForRepo(r.Context(), a, repo, value, gitservice.ProviderContextOptions{
		Store: h.o.Store, Secrets: h.o.Secrets, RefreshRemote: h.refreshRemote, ProviderFactory: h.o.ProviderFactory,
		CanEditWorkspace: func(ctx context.Context, a auth.Context, workspace string) error {
			return h.o.Policy.Workspace(ctx, a, workspace, auth.Editor)
		},
	}, h.o.Proof)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, created)
}

func (h *Handler) prList(w http.ResponseWriter, r *http.Request, a auth.Context, repo gitservice.Repo) {
	query, queryErr := parseQuery(r)
	if queryErr != nil {
		httpjson.Text(w, 400, queryErr.Error())
		return
	}
	state := query.Get("state")
	if !query.Has("state") {
		state = "open"
	}
	switch state {
	case "open", "merged", "declined", "all":
	default:
		problem(w, r, invalid("bad pr state: "+state))
		return
	}
	page, e := queryUint(query, "page", 1)
	if e != nil {
		httpjson.Text(w, 400, e.Error())
		return
	}
	per, e := queryUint(query, "per_page", 50)
	if e != nil {
		httpjson.Text(w, 400, e.Error())
		return
	}
	fresh, e := queryBool(query, "fresh", false)
	if e != nil {
		httpjson.Text(w, 400, e.Error())
		return
	}
	review := query.Get("review")
	if review != "" && review != "me" {
		problem(w, r, invalid("bad review filter: "+review))
		return
	}
	page = max(1, min(10000, page))
	per = max(1, min(100, per))
	provider, remote, _, err := h.providerContext(r.Context(), a, repo)
	if err != nil {
		problem(w, r, err)
		return
	}
	if fresh {
		if inv, ok := provider.(gitservice.RepoReadInvalidator); ok {
			inv.InvalidateRepoReads(remote)
		}
	}
	var items gitservice.PrPage
	if review == "me" {
		inbox, ok := provider.(gitservice.PRReviewInboxLister)
		if !ok {
			problem(w, r, core.Error{Kind: core.Conflict, Detail: "review inbox filter is not supported for this provider"})
			return
		}
		items, err = inbox.ListReviewRequested(r.Context(), remote, page, per)
	} else {
		items, err = provider.ListPRs(r.Context(), remote, state, page, per)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	if items.Items == nil {
		items.Items = []gitservice.PrSummary{}
	}
	writeJSON(w, r, 200, gitservice.PrListResponse{Items: items.Items, HasMore: items.HasMore, Page: page, PerPage: per})
}

type resolvedPRBody struct{ Resolved bool }
type changesPRBody struct{ Body *string }
type extractedPRBody struct {
	Create      *gitservice.CreatePrRequest
	Resolve     *resolvedPRBody
	Comment     *gitservice.NewPrCommentRequest
	Changes     *changesPRBody
	Merge       *gitservice.MergePrRequest
	Update      *gitservice.UpdatePrRequest
	Reviewers   *gitservice.EditPrReviewersRequest
	EditComment *gitservice.EditPrCommentRequest
}

const maxReviewerEditNames = 30

func prFreshQuery(w http.ResponseWriter, r *http.Request) (bool, bool) {
	query, queryErr := parseQuery(r)
	if queryErr != nil {
		httpjson.Text(w, 400, queryErr.Error())
		return false, false
	}
	fresh, err := queryBool(query, "fresh", false)
	if err != nil {
		httpjson.Text(w, 400, err.Error())
		return false, false
	}
	return fresh, true
}

func normalizeReviewerEdit(rawAdd, rawRemove []string) ([]string, []string, error) {
	clean := func(names []string) []string {
		out := []string{}
		seen := map[string]bool{}
		for _, raw := range names {
			n := strings.TrimLeft(strings.TrimSpace(raw), "@")
			key := strings.ToLower(n)
			if n != "" && !seen[key] {
				seen[key] = true
				out = append(out, n)
			}
		}
		return out
	}
	add, remove := clean(rawAdd), clean(rawRemove)
	if len(add) == 0 && len(remove) == 0 {
		return nil, nil, invalid("name at least one reviewer to add or remove")
	}
	if len(add)+len(remove) > maxReviewerEditNames {
		return nil, nil, invalid("at most 30 reviewers per change")
	}
	removeSet := map[string]bool{}
	for _, name := range remove {
		removeSet[strings.ToLower(name)] = true
	}
	for _, name := range add {
		if removeSet[strings.ToLower(name)] {
			return nil, nil, invalid(name + " is both added and removed")
		}
	}
	return add, remove, nil
}

func extractPRBody(w http.ResponseWriter, r *http.Request, p map[string]string) (extractedPRBody, bool) {
	var body extractedPRBody
	switch {
	case p["number"] == "" && r.Method == "POST":
		element := httpjson.Field{Kind: httpjson.String}
		value, ok := decode[gitservice.CreatePrRequest](w, r, httpjson.Schema{Name: "CreatePrReq", Fields: []httpjson.Field{stringField("title", true), stringField("description", true), stringField("source_branch", true), stringField("target_branch", true), stringField("proof_pack_id", false), {Name: "allow_unproven", Kind: httpjson.Bool, Nullable: true}, {Name: "draft", Kind: httpjson.Bool, Nullable: true}, {Name: "reviewers", Kind: httpjson.Array, Nullable: true, Element: &element}}})
		if !ok {
			return body, false
		}
		body.Create = &value
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/resolve"):
		value, ok := decode[resolvedPRBody](w, r, httpjson.Schema{Name: "ResolvePrThreadReq", Fields: []httpjson.Field{field("resolved", httpjson.Bool, true, false)}})
		if !ok {
			return body, false
		}
		body.Resolve = &value
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/comments"):
		value, ok := decode[gitservice.NewPrCommentRequest](w, r, commentSchema())
		if !ok {
			return body, false
		}
		body.Comment = &value
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/request-changes"):
		value, ok := decode[changesPRBody](w, r, httpjson.Schema{Name: "RequestChangesReq", Fields: []httpjson.Field{stringField("body", false)}})
		if !ok {
			return body, false
		}
		body.Changes = &value
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/merge"):
		value, ok := decode[gitservice.MergePrRequest](w, r, httpjson.Schema{Name: "MergePrReq", Fields: []httpjson.Field{{Name: "strategy", Kind: httpjson.Enum, Default: true, Variants: []string{"merge", "squash", "rebase"}}, {Name: "delete_source_branch", Kind: httpjson.Bool, Default: true}, {Name: "expected_head_sha", Kind: httpjson.String, Nullable: true, Default: true}}})
		if !ok {
			return body, false
		}
		body.Merge = &value
	case r.Method == "PUT" && strings.HasSuffix(r.URL.Path, "/reviewers"):
		element := httpjson.Field{Kind: httpjson.String}
		value, ok := decode[gitservice.EditPrReviewersRequest](w, r, httpjson.Schema{Name: "EditPrReviewersReq", Fields: []httpjson.Field{{Name: "add", Kind: httpjson.Array, Nullable: true, Default: true, Element: &element}, {Name: "remove", Kind: httpjson.Array, Nullable: true, Default: true, Element: &element}}})
		if !ok {
			return body, false
		}
		body.Reviewers = &value
	case r.Method == "PATCH" && p["cid"] != "":
		value, ok := decode[gitservice.EditPrCommentRequest](w, r, httpjson.Schema{Name: "EditPrCommentReq", Fields: []httpjson.Field{stringField("body", true)}})
		if !ok {
			return body, false
		}
		body.EditComment = &value
	case r.Method == "PATCH":
		value, ok := decode[gitservice.UpdatePrRequest](w, r, httpjson.Schema{Name: "UpdatePrReq", Fields: []httpjson.Field{stringField("title", false), stringField("description", false)}})
		if !ok {
			return body, false
		}
		body.Update = &value
	}
	return body, true
}

func clampCommentCanReactFalse(comments []gitservice.PrComment) {
	for i := range comments {
		f := false
		comments[i].CanReact = &f
		if len(comments[i].Replies) > 0 {
			clampCommentCanReactFalse(comments[i].Replies)
		}
	}
}
