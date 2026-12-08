//go:build (darwin || linux) && otto_git_plugin_only

package daemon

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/gitread"
	"otto/internal/httpjson"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
)

const (
	installedGitRepos     = "/api/v1/git/repos"
	installedGitWorkspace = "/api/v1/workspaces/{id}/repos"
	installedGitStatusURL = "/api/v1/repos/{id}/status"
)

type installedGitReads struct {
	life     context.Context
	cancel   context.CancelFunc
	repos    gitread.Repository
	tokens   *auth.Repo
	policy   *gitread.Policy
	packages *spa.FirstPartyPluginUI
	permit   chan struct{}
}

func dispatchInstalledGitReads(life context.Context, next http.Handler, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, packages *spa.FirstPartyPluginUI) (http.Handler, func()) {
	if packages == nil {
		return next, nil
	}
	ctx, cancel := context.WithCancel(life)
	h := &installedGitReads{
		life: ctx, cancel: cancel, repos: gitread.NewRepository(store), tokens: tokens,
		policy: gitread.NewPolicy(store, func(r *http.Request, a auth.Context, _ string) error {
			return policy.managedWrite(r, a)
		}),
		packages: packages, permit: make(chan struct{}, 1),
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pattern, id := installedGitReadRoute(r)
		if pattern == "" {
			next.ServeHTTP(w, r)
			return
		}
		h.serve(w, r, pattern, id)
	})
	return handler, h.cancel
}

func installedGitReadRoute(r *http.Request) (pattern, id string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return "", ""
	}
	escaped := r.URL.EscapedPath()
	if escaped == installedGitRepos {
		return installedGitRepos, ""
	}
	for _, spec := range []struct{ prefix, suffix, pattern string }{
		{"/api/v1/workspaces/", "/repos", installedGitWorkspace},
		{"/api/v1/repos/", "/status", installedGitStatusURL},
	} {
		tail, ok := strings.CutPrefix(escaped, spec.prefix)
		if !ok {
			continue
		}
		part, ok := strings.CutSuffix(tail, spec.suffix)
		if !ok || part == "" || strings.Contains(part, "/") {
			continue
		}
		id, err := url.PathUnescape(part)
		if err == nil {
			return spec.pattern, id
		}
	}
	return "", ""
}

func (h *installedGitReads) serve(w http.ResponseWriter, r *http.Request, pattern, id string) {
	telemetryrequest.SelectedRoute(r, pattern)
	actor, err := gitread.Authenticate(h.tokens, r)
	if err == nil {
		err = gitread.AcceptActor(actor)
	}
	if err == nil {
		err = h.policy.Authorize(r, actor, pattern)
	}
	if err != nil {
		writeInstalledGitProblem(w, r, err)
		return
	}
	if pattern == installedGitStatusURL {
		h.status(w, r, actor, id)
		return
	}
	h.list(w, r, actor, id)
}

func (h *installedGitReads) list(w http.ResponseWriter, r *http.Request, actor auth.Context, workspace string) {
	ctx := r.Context()
	if workspace != "" {
		if err := h.policy.Workspace(ctx, actor, workspace, auth.Viewer); err != nil {
			writeInstalledGitProblem(w, r, err)
			return
		}
	}
	if !h.withWorker(ctx, func(_ context.Context, worker spa.CachedFirstPartyWorker) bool {
		return worker.RecheckForLaunch()
	}) {
		installedGitUnavailable(w, r)
		return
	}
	var rows []gitread.Repo
	var err error
	if workspace != "" {
		rows, err = h.repos.ListRepos(ctx, workspace)
	} else {
		rows, err = h.repos.ListAllRepos(ctx)
	}
	if err != nil {
		writeInstalledGitProblem(w, r, err)
		return
	}
	visible := []gitread.Repo{}
	for _, row := range rows {
		if workspace == "" && !actor.EffectiveUser.IsRoot && h.policy.Workspace(ctx, actor, row.WorkspaceID, auth.Viewer) != nil {
			continue
		}
		info, err := os.Stat(row.Path)
		if err != nil || !info.IsDir() {
			continue
		}
		if row.RemoteURL != nil {
			forge := gitread.Forge(*row.RemoteURL)
			row.Forge = &forge
		}
		visible = append(visible, row)
	}
	writeJSON(w, r, http.StatusOK, visible)
}

func (h *installedGitReads) status(w http.ResponseWriter, r *http.Request, actor auth.Context, id string) {
	ctx := r.Context()
	row, err := h.repos.GetRepo(ctx, id)
	if err == nil {
		err = h.policy.Workspace(ctx, actor, row.WorkspaceID, auth.Viewer)
	}
	if err != nil {
		writeInstalledGitProblem(w, r, err)
		return
	}
	if _, err := gitread.ParseStatusFresh(r); err != nil {
		httpjson.Text(w, http.StatusBadRequest, err.Error())
		return
	}
	info, err := os.Stat(row.Path)
	if err != nil || !info.IsDir() {
		writeInstalledGitProblem(w, r, core.Error{Kind: core.NotFound, Detail: "repo path missing: " + row.Path})
		return
	}
	var out gitread.RepoStatus
	if !h.withWorker(ctx, func(attempt context.Context, worker spa.CachedFirstPartyWorker) bool {
		recheck := func() bool {
			current, err := h.repos.GetRepo(attempt, row.ID)
			return err == nil && current.Path == row.Path && current.WorkspaceID == row.WorkspaceID &&
				h.policy.Authorize(r.WithContext(attempt), actor, installedGitStatusURL) == nil &&
				h.policy.Workspace(attempt, actor, row.WorkspaceID, auth.Viewer) == nil
		}
		sameRepo := sameInstalledGitCheckout(row.Path, info)
		if sameRepo == nil {
			return false
		}
		selectionCurrent := func() bool { return sameRepo() && recheck() && worker.RecheckForLaunch() }
		status, ok := gitread.RunStatus(attempt, worker.Executable(), selectionCurrent, row.Path)
		if ok && attempt.Err() == nil && selectionCurrent() {
			out = status
			return true
		}
		return false
	}) {
		installedGitUnavailable(w, r)
		return
	}
	w.Header().Set("x-otto-status-cache", "miss")
	writeJSON(w, r, http.StatusOK, out)
}

func sameInstalledGitCheckout(path string, before os.FileInfo) func() bool {
	if !utf8.ValidString(path) || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil
	}
	physical, err := filepath.EvalSymlinks(path)
	if err != nil || physical != path {
		return nil
	}
	dotGit := filepath.Join(path, ".git")
	beforeGit, err := os.Lstat(dotGit)
	if err != nil || !beforeGit.IsDir() {
		return nil
	}
	return func() bool {
		after, err := os.Lstat(path)
		if err != nil || !os.SameFile(before, after) {
			return false
		}
		afterGit, err := os.Lstat(dotGit)
		return err == nil && os.SameFile(beforeGit, afterGit)
	}
}

func (h *installedGitReads) withWorker(ctx context.Context, run func(context.Context, spa.CachedFirstPartyWorker) bool) bool {
	if ctx.Err() != nil || h.life.Err() != nil {
		return false
	}
	attempt, cancel := context.WithTimeout(ctx, gitHistoryWorkerWait)
	stop := context.AfterFunc(h.life, cancel)
	defer cancel()
	defer stop()
	select {
	case h.permit <- struct{}{}:
	case <-attempt.Done():
		return false
	}
	if attempt.Err() != nil || h.life.Err() != nil {
		<-h.permit
		return false
	}
	done := make(chan bool, 1)
	go func() {
		ok := false
		defer func() {
			<-h.permit
			done <- ok
		}()
		if _, ready := h.packages.ResolveActive("git"); !ready || attempt.Err() != nil {
			return
		}
		worker, ready := h.packages.TryCachedGitHistoryWorker(gitHistoryWorkerPin)
		if ready && attempt.Err() == nil {
			ok = run(attempt, worker)
		}
	}()
	select {
	case ok := <-done:
		return ok && attempt.Err() == nil
	case <-attempt.Done():
		return false
	}
}

func writeInstalledGitProblem(w http.ResponseWriter, r *http.Request, err error) {
	status, problem := core.AsProblem(err)
	writeJSON(w, r, status, problem)
}

func installedGitUnavailable(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, r, http.StatusServiceUnavailable, core.Problem{Code: "upstream", Message: "built-in git runtime is disabled in this edition; installed Git read capability is unavailable"})
}
