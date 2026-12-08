package githttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"strings"
)

func (h *Handler) collectionsHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string, push bool) {
	var req struct {
		Files   []gitservice.CollectionFile `json:"files"`
		Message string                      `json:"message"`
		Branch  *string                     `json:"branch"`
	}
	if push {
		schema := httpjson.Schema{Name: "CollectionFile", Fields: []httpjson.Field{stringField("name", true), stringField("content", true)}}
		element := httpjson.Field{Kind: httpjson.Struct, Schema: &schema}
		value, ok := decode[struct {
			Files   []gitservice.CollectionFile `json:"files"`
			Message string                      `json:"message"`
			Branch  *string                     `json:"branch"`
		}](w, r, httpjson.Schema{Name: "PushCollectionsReq", Fields: []httpjson.Field{{Name: "files", Kind: httpjson.Array, Required: true, Element: &element}, stringField("message", true), stringField("branch", false)}})
		if !ok {
			return
		}
		req = value
	}
	lock := h.repoLock(p["id"])
	lock.Lock()
	defer lock.Unlock()
	remote := h.remoteLock(p["id"])
	remote.Lock()
	defer remote.Unlock()
	repo, git, ok := h.repo(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	if !push {
		token, err := h.optionalToken(r, a, repo)
		if err != nil {
			problem(w, r, err)
			return
		}
		_, _ = git.PullOutcomeMode(r.Context(), "merge", token)
		writeJSON(w, r, 200, map[string]any{"files": gitservice.ReadCollectionFiles(repo.Path)})
		return
	}
	if req.Branch != nil {
		branch := strings.TrimSpace(*req.Branch)
		if branch != "" {
			current, _ := git.CurrentBranch(r.Context())
			if current != branch || current == "HEAD" {
				if err := git.Checkout(r.Context(), branch, !git.BranchExists(r.Context(), branch)); err != nil {
					problem(w, r, err)
					return
				}
			}
		}
	}
	files := make([]gitservice.CollectionFile, len(req.Files))
	paths := make([]string, len(files))
	for i, file := range req.Files {
		paths[i] = gitservice.CollectionRelativePath(file.Name)
		files[i] = gitservice.CollectionFile{Name: paths[i], Content: file.Content}
	}
	if err := git.WriteCollectionFiles(files); err != nil {
		problem(w, r, err)
		return
	}
	if err := git.Stage(r.Context(), paths); err != nil {
		problem(w, r, err)
		return
	}
	// A prior attempt can have committed these files before its push failed.
	// Compare only collection paths so unrelated staged work stays in the index.
	var sha string
	var err error
	if len(paths) > 0 {
		args := append([]string{"--literal-pathspecs", "diff", "--cached", "--name-only", "-z", "--"}, paths...)
		var staged string
		staged, err = git.RunRead(h.lifecycle, args)
		if err == nil && staged == "" {
			sha, err = git.RevParse(h.lifecycle, "HEAD")
		}
	}
	if err == nil && sha == "" {
		sha, err = git.CommitOnly(h.lifecycle, req.Message, paths)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	token, err := h.optionalToken(r, a, repo)
	if err != nil {
		problem(w, r, err)
		return
	}
	output, err := git.PushWith(h.lifecycle, nil, false, token)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, map[string]any{"commit": sha, "push": output, "files": len(paths)})
}
