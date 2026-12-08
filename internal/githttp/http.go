package githttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/gitread"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"otto/internal/telemetryrequest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func (h *Handler) add(method, pattern string, handler func(http.ResponseWriter, *http.Request, auth.Context, map[string]string)) {
	h.routes = append(h.routes, route{method, "/api/v1" + pattern, handler})
}
func match(pattern, path string) (map[string]string, bool) {
	want, actual := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(actual) {
		return nil, false
	}
	params := map[string]string{}
	for i, part := range want {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			if actual[i] == "" {
				return nil, false
			}
			value, err := url.PathUnescape(actual[i])
			if err != nil {
				return nil, false
			}
			params[part[1:len(part)-1]] = value
		} else if part != actual[i] {
			return nil, false
		}
	}
	return params, true
}
func (h *Handler) Handles(r *http.Request) bool {
	for _, route := range h.routes {
		if _, ok := match(route.pattern, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}
func problem(w http.ResponseWriter, r *http.Request, err error) {
	status, body := core.AsProblem(err)
	writeJSON(w, r, status, body)
}
func writeJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		status = 500
		data = []byte(`{"code":"internal","message":"internal: JSON encoding failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(data)
	}
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		problem(w, r, core.Error{Kind: core.Upstream, Detail: "git service is shutting down"})
		return
	}
	h.tasks.Add(1)
	h.mu.Unlock()
	defer h.tasks.Done()
	selected := h.selectPattern(r.URL.EscapedPath())
	telemetryrequest.SelectedRoute(r, selected)
	allow := []string{}
	for _, route := range h.routes {
		if route.pattern != selected {
			continue
		}
		params, ok := match(route.pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		allow = append(allow, route.method)
		if r.Method != route.method && !(r.Method == "HEAD" && route.method == "GET") {
			continue
		}
		a, err := h.o.Resolve(r)
		if err != nil {
			problem(w, r, err)
			return
		}
		if err := gitread.AcceptActor(a); err != nil {
			problem(w, r, err)
			return
		}
		if err := h.o.Policy.Authorize(r, a, route.pattern); err != nil {
			problem(w, r, err)
			return
		}
		if id := params["id"]; id != "" && strings.Contains(route.pattern, "/repos/{id}") && r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS" {
			preGen := h.statusGeneration(id)
			defer func() {
				if h.statusGeneration(id) == preGen {
					h.invalidate(id)
				}
			}()
		}
		route.handler(w, r, a, params)
		return
	}
	if len(allow) > 0 {
		sort.Strings(allow)
		for _, method := range allow {
			if method == "GET" {
				allow = append(allow, "HEAD")
				break
			}
		}
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
		return
	}
	problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
}
func (h *Handler) repo(w http.ResponseWriter, r *http.Request, a auth.Context, id string, role auth.Role) (gitservice.Repo, *gitservice.LocalGit, bool) {
	repo, err := h.o.Store.GetRepo(r.Context(), id)
	if err == nil {
		err = h.o.Policy.Workspace(r.Context(), a, repo.WorkspaceID, role)
	}
	if err != nil {
		problem(w, r, err)
		return repo, nil, false
	}
	return repo, h.local(repo, auth.RequestIsPerson(r.Context())), true
}
func decode[T any](w http.ResponseWriter, r *http.Request, schema httpjson.Schema) (T, bool) {
	var result T
	fields, ok := httpjson.Decode(w, r, schema)
	if !ok {
		return result, false
	}
	return decodeGitFields[T](w, fields, schema)
}
func field(name string, kind httpjson.Kind, required, nullable bool) httpjson.Field {
	return httpjson.Field{Name: name, Kind: kind, Required: required, Nullable: nullable}
}
func stringField(name string, required bool) httpjson.Field {
	return field(name, httpjson.String, required, !required)
}
func boolField(name string) httpjson.Field { return field(name, httpjson.Bool, false, false) }
func pathsSchema(name string, extra ...httpjson.Field) httpjson.Schema {
	element := httpjson.Field{Kind: httpjson.String}
	fields := []httpjson.Field{{Name: "paths", Kind: httpjson.Array, Required: true, Element: &element}}
	return httpjson.Schema{Name: name, Fields: append(fields, extra...)}
}
func (h *Handler) register() {
	h.registerProviders()
	h.registerGitopsRoutes()
	h.registerMerge()
	h.registerRecovery()
	h.registerOps()
	h.registerNetwork()
	h.add("POST", "/repos/{id}/stash", h.stashHTTP)
	h.add("POST", "/repos/{id}/tag/push", h.tagPushHTTP)
	h.registerWorktreeCreateSetup()
	h.add("POST", "/repos/{id}/api-collections/pull", func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
		h.collectionsHTTP(w, r, a, p, false)
	})
	h.add("POST", "/repos/{id}/api-collections/push", func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
		h.collectionsHTTP(w, r, a, p, true)
	})
	h.add("GET", "/repos/{id}/blame", h.blameHTTP)
	h.add("GET", "/repos/{id}/file", h.fileHTTP)
	h.registerWorktrees()
	h.add("GET", "/git/accounts", h.listAccounts)
	h.add("POST", "/git/accounts", h.createAccount)
	h.add("PATCH", "/git/accounts/{id}", h.updateAccount)
	h.add("DELETE", "/git/accounts/{id}", h.deleteAccount)
	h.add("GET", "/git/repos", h.listRepos)
	h.add("GET", "/workspaces/{id}/repos", h.listRepos)
	h.add("POST", "/workspaces/{id}/repos", h.addRepo)
	h.add("POST", "/workspaces/{id}/repos/detect", h.detectRepo)
	h.add("DELETE", "/repos/{id}", h.deleteRepo)
	h.add("PATCH", "/repos/{id}", h.updateRepo)
	for _, action := range []string{"status", "branches", "refs", "log", "diff", "stashes", "cleanup-base", "overview"} {
		action := action
		h.add("GET", "/repos/{id}/"+action, func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
			h.readLocal(w, r, a, p, action)
		})
	}
	h.add("PUT", "/repos/{id}/cleanup-base", h.setCleanupBase)
	for _, action := range []string{"stage", "unstage", "discard", "commit", "checkout", "cherry-pick", "revert", "branch", "branch/rename", "branch/delete", "tag", "tag/delete", "stage-hunk"} {
		action := action
		h.add("POST", "/repos/{id}/"+action, func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
			h.writeLocal(w, r, a, p, action)
		})
	}
}
func (h *Handler) readLocal(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string, action string) {
	repo, git, ok := h.repo(w, r, a, p["id"], auth.Viewer)
	if !ok {
		return
	}
	var result any
	var err error
	switch action {
	case "status":
		fresh, parseErr := gitread.ParseStatusFresh(r)
		if parseErr != nil {
			httpjson.Text(w, 400, parseErr.Error())
			return
		}
		h.touchWatcher(repo, git)
		git.SeedCommitGraph()
		if fresh {
			h.invalidate(p["id"])
		}
		body, cache, fetchErr := h.statusBody(r.Context(), p["id"], git)
		if fetchErr != nil {
			problem(w, r, fetchErr)
			return
		}
		w.Header().Set("x-otto-status-cache", cache)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		if r.Method != "HEAD" {
			_, _ = w.Write(body)
		}
		return
	case "branches":
		result, err = git.Branches(r.Context())
	case "refs":
		result, err = git.Refs(r.Context(), h.o.Store.CleanupBase(r.Context(), p["id"]))
	case "stashes":
		result, err = git.StashList(r.Context())
	case "cleanup-base":
		base := h.o.Store.CleanupBase(r.Context(), p["id"])
		result = map[string]any{"base_branch": base, "resolved": git.ResolveCleanupBase(r.Context(), base)}
	case "overview":
		h.overviewHTTP(w, r, repo, git)
		return
	case "log":
		query, parseErr := parseQuery(r)
		if parseErr != nil {
			httpjson.Text(w, 400, parseErr.Error())
			return
		}
		options := gitservice.LogOptions{Limit: 50, Path: trimOption(query.Get("path")), Grep: trimOption(query.Get("grep")), Author: trimOption(query.Get("author")), Until: trimOption(query.Get("until"))}
		options.Limit, err = queryUint(query, "limit", 50)
		if err == nil {
			options.Skip, err = queryUint(query, "skip", 0)
		}
		if err == nil {
			options.All, err = queryBool(query, "all", false)
		}
		if err == nil {
			options.Follow, err = queryBool(query, "follow", false)
		}
		if err != nil {
			httpjson.Text(w, 400, err.Error())
			return
		}
		result, err = git.Log(r.Context(), options)
	case "diff":
		query, parseErr := parseQuery(r)
		if parseErr != nil {
			httpjson.Text(w, 400, parseErr.Error())
			return
		}
		targetValue := query.Get("target")
		if targetValue == "" {
			targetValue = "worktree"
		}
		target, parseErr := gitservice.ParseDiffTarget(targetValue)
		if parseErr != nil {
			problem(w, r, parseErr)
			return
		}
		summary, parseErr := queryBool(query, "summary", false)
		if parseErr != nil {
			httpjson.Text(w, 400, parseErr.Error())
			return
		}
		full, parseErr := queryBool(query, "full", false)
		if parseErr != nil {
			httpjson.Text(w, 400, parseErr.Error())
			return
		}
		options := gitservice.DiffOptions{Path: blankOption(query.Get("path")), OldPath: blankOption(query.Get("old_path")), Summary: summary}
		if !summary {
			caps := gitservice.DefaultDiffCaps
			if full && options.Path != nil {
				caps = gitservice.FullFileDiffCaps
			}
			options.Caps = &caps
		}
		body, cache, diffErr := h.cachedDiff(r.Context(), git, target, options)
		if diffErr != nil {
			problem(w, r, diffErr)
			return
		}
		w.Header().Set("x-otto-diff-cache", cache)
		writeJSONBytes(w, r, body)
		return
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, result)
}
func (h *Handler) statusBody(ctx context.Context, id string, git *gitservice.LocalGit) ([]byte, string, error) {
	for {
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			return nil, "miss", core.Error{Kind: core.Upstream, Detail: "git service is shutting down"}
		}
		h.touchStatusLocked(id)
		entry := h.status[id]
		generation := h.generation[id]
		if entry != nil && entry.generation == generation && entry.body != nil && time.Since(entry.at) < time.Second {
			data := append([]byte(nil), entry.body...)
			h.mu.Unlock()
			return data, "hit", nil
		}
		if entry != nil && entry.running && entry.generation == generation {
			done := entry.done
			entry.waiters++
			h.mu.Unlock()
			select {
			case <-ctx.Done():
				h.mu.Lock()
				entry.waiters--
				if entry.waiters == 0 {
					entry.cancel()
					if h.status[id] == entry {
						delete(h.status, id)
					}
				}
				h.mu.Unlock()
				return nil, "miss", ctx.Err()
			case <-done:
				h.mu.Lock()
				entry.waiters--
				data := append([]byte(nil), entry.body...)
				flightErr := entry.err
				h.mu.Unlock()
				return data, "miss", flightErr
			}
		}
		shared, cancel := context.WithCancel(h.lifecycle)
		entry = &statusEntry{generation: generation, running: true, done: make(chan struct{}), cancel: cancel, waiters: 1}
		h.status[id] = entry
		h.tasks.Add(1)
		h.mu.Unlock()
		var body []byte
		var err error
		finished := make(chan struct{})
		go func() {
			defer h.tasks.Done()
			defer close(finished)
			started := time.Now()
			status, readErr := git.Status(shared)
			elapsed := time.Since(started)
			err = readErr
			if err == nil {
				body, err = json.Marshal(status)
			}
			h.mu.Lock()
			h.statusDuration[id] = elapsed
			entry.running = false
			entry.err = err
			if err == nil {
				entry.body = body
				entry.at = time.Now()
			}
			close(entry.done)
			h.mu.Unlock()
			cancel()
		}()
		select {
		case <-ctx.Done():
			h.mu.Lock()
			entry.waiters--
			if entry.waiters == 0 {
				entry.cancel()
				if h.status[id] == entry {
					delete(h.status, id)
				}
			}
			h.mu.Unlock()
			return nil, "miss", ctx.Err()
		case <-finished:
			h.mu.Lock()
			entry.waiters--
			h.mu.Unlock()
			return body, "miss", err
		}
	}
}
func trimOption(value string) *string { return blankOption(strings.TrimSpace(value)) }
func blankOption(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
func parseQuery(r *http.Request) (url.Values, error) { return gitread.ParseQuery(r) }
func queryUint(values url.Values, key string, fallback uint32) (uint32, error) {
	if !values.Has(key) {
		return fallback, nil
	}
	value, err := strconv.ParseUint(values.Get(key), 10, 32)
	if err != nil {
		return 0, fmt.Errorf("Failed to deserialize query string: %s: invalid digit found in string", key)
	}
	return uint32(value), nil
}
func queryBool(values url.Values, key string, fallback bool) (bool, error) {
	if !values.Has(key) {
		return fallback, nil
	}
	switch values.Get(key) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, fmt.Errorf("Failed to deserialize query string: %s: provided string was not `true` or `false`", key)
}

func writeJSONBytes(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(200)
	if r.Method != "HEAD" {
		_, _ = w.Write(body)
	}
}

// Axum/matchit chooses a static path before method dispatch. A static
// method mismatch must never fall through to a parameter route.
func (h *Handler) selectPattern(path string) string {
	selected, best := "", ""
	for _, route := range h.routes {
		if _, ok := match(route.pattern, path); !ok {
			continue
		}
		var score strings.Builder
		for _, part := range strings.Split(route.pattern, "/") {
			if strings.HasPrefix(part, "{") {
				score.WriteByte('0')
			} else {
				score.WriteByte('1')
			}
		}
		if value := score.String(); selected == "" || value > best {
			selected, best = route.pattern, value
		}
	}
	return selected
}

func (h *Handler) overviewHTTP(w http.ResponseWriter, r *http.Request, repo gitservice.Repo, git *gitservice.LocalGit) {
	ctx := r.Context()
	h.touchWatcher(repo, git)
	git.SeedCommitGraph()

	var statusRaw []byte
	var statusCache string
	var statusErr error
	var refs *gitservice.RefsResponse
	var stashes *[]gitservice.StashInfo
	var worktrees *[]gitservice.WorktreeInfo
	var submodules *[]gitservice.SubmoduleInfo

	subBudget := h.overviewSubBudget
	if subBudget <= 0 {
		subBudget = 3 * time.Second
	}
	subCtx, cancelSub := context.WithTimeout(ctx, subBudget)
	defer cancelSub()

	var wg sync.WaitGroup
	wg.Add(5)
	go func() {
		defer wg.Done()
		statusRaw, statusCache, statusErr = h.statusBody(ctx, repo.ID, git)
	}()
	go func() {
		defer wg.Done()
		if v, err := git.Refs(ctx, h.o.Store.CleanupBase(ctx, repo.ID)); err == nil {
			refs = &v
		}
	}()
	go func() {
		defer wg.Done()
		if v, err := git.StashList(ctx); err == nil {
			if v == nil {
				v = []gitservice.StashInfo{}
			}
			stashes = &v
		}
	}()
	go func() {
		defer wg.Done()
		if v, err := git.Worktrees(ctx); err == nil {
			if v == nil {
				v = []gitservice.WorktreeInfo{}
			}
			worktrees = &v
		}
	}()
	go func() {
		defer wg.Done()
		if v, err := git.Submodules(subCtx); err == nil {
			if v == nil {
				v = []gitservice.SubmoduleInfo{}
			}
			submodules = &v
		}
	}()
	wg.Wait()

	if statusErr != nil {
		problem(w, r, statusErr)
		return
	}
	w.Header().Set("x-otto-status-cache", statusCache)
	writeJSON(w, r, 200, struct {
		Status     json.RawMessage             `json:"status"`
		Refs       *gitservice.RefsResponse    `json:"refs"`
		Stashes    *[]gitservice.StashInfo     `json:"stashes"`
		Worktrees  *[]gitservice.WorktreeInfo  `json:"worktrees"`
		Submodules *[]gitservice.SubmoduleInfo `json:"submodules"`
	}{
		Status:     json.RawMessage(statusRaw),
		Refs:       refs,
		Stashes:    stashes,
		Worktrees:  worktrees,
		Submodules: submodules,
	})
}
