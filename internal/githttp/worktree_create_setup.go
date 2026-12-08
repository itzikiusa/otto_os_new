package githttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"path/filepath"
	"strings"
)

func (h *Handler) registerWorktreeCreateSetup() {
	h.add("POST", "/repos/{id}/worktrees", h.worktreeCreateHTTP)
	h.add("POST", "/repos/{id}/worktrees/setup", h.worktreeSetupHTTP)
}

func mainCheckoutPath(git *gitservice.LocalGit, rows []gitservice.WorktreeInfo) string {
	for _, row := range rows {
		if row.IsMain {
			return row.Path
		}
	}
	return git.Path()
}

func (h *Handler) worktreeCreateHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	type createReq struct {
		Branch string  `json:"branch"`
		Base   *string `json:"base"`
	}
	type createResp struct {
		gitservice.WorktreeInfo
		Prepared gitservice.WorktreePrepared `json:"prepared"`
	}
	req, ok := decode[createReq](w, r, httpjson.Schema{
		Name: "WorktreeCreateReq",
		Fields: []httpjson.Field{
			stringField("branch", true),
			stringField("base", false),
		},
	})
	if !ok {
		return
	}
	lock := h.repoLock(p["id"])
	lock.Lock()
	defer lock.Unlock()

	_, git, ok := h.repo(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	info, err := git.WorktreeCreate(r.Context(), req.Branch, req.Base)
	if err != nil {
		problem(w, r, err)
		return
	}
	rows, _ := git.Worktrees(r.Context())
	mainPath := mainCheckoutPath(git, rows)
	mainGit := git
	if mainPath != git.Path() {
		mainGit = gitservice.New(mainPath, h.o.LocalOptions)
		defer mainGit.Close()
	}
	prepared := mainGit.PrepareWorktree(r.Context(), info.Path)
	if name, _, found := h.o.Store.WorktreeSetup(r.Context(), mainPath); found {
		prepared.Setup = &name
	}
	writeJSON(w, r, 200, createResp{WorktreeInfo: info, Prepared: prepared})
}

func (h *Handler) worktreeSetupHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	type setupReq struct {
		Path string `json:"path"`
	}
	req, ok := decode[setupReq](w, r, httpjson.Schema{
		Name:   "WorktreeSetupReq",
		Fields: []httpjson.Field{stringField("path", true)},
	})
	if !ok {
		return
	}
	if !auth.RequestIsPerson(r.Context()) {
		problem(w, r, forbidden("only a person can run a worktree's setup"))
		return
	}
	_, git, ok := h.repo(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	rows, err := git.Worktrees(r.Context())
	if err != nil {
		problem(w, r, err)
		return
	}
	want, err := filepath.EvalSymlinks(strings.TrimSpace(req.Path))
	if err != nil {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "worktree"})
		return
	}
	foundLinked := false
	for _, row := range rows {
		if row.IsMain {
			continue
		}
		if got, sErr := filepath.EvalSymlinks(row.Path); sErr == nil && got == want {
			foundLinked = true
			break
		}
	}
	if !foundLinked {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "worktree"})
		return
	}
	mainPath := mainCheckoutPath(git, rows)
	name, command, found := h.o.Store.WorktreeSetup(r.Context(), mainPath)
	if !found {
		if canonMain, cErr := filepath.EvalSymlinks(mainPath); cErr == nil && canonMain != mainPath {
			name, command, found = h.o.Store.WorktreeSetup(r.Context(), canonMain)
		}
	}
	if !found {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "worktree setup"})
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.WriteHeader(200)
	flusher, _ := w.(http.Flusher)
	emit := func(payload any) {
		if raw, mErr := json.Marshal(payload); mErr == nil {
			_, _ = w.Write(append(raw, '\n'))
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
	result := gitservice.RunWorktreeSetup(h.lifecycle, name, command, want, func(line string) {
		emit(map[string]any{"line": line})
	})
	emit(map[string]any{"result": result})
}
