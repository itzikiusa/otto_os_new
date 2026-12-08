package githttp

import (
	"errors"
	"fmt"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"slices"
	"strings"
)

func (h *Handler) registerGitopsRoutes() {
	h.add("GET", "/repos/{id}/stashes/{sha}", h.stashDetailHTTP)
	h.add("POST", "/repos/{id}/branches/delete", h.branchesDeleteHTTP)
}

func gitopsErrText(err error) string {
	var ce core.Error
	if errors.As(err, &ce) && ce.Detail != "" {
		return ce.Detail
	}
	return err.Error()
}

func (h *Handler) stashDetailHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	_, git, ok := h.repo(w, r, a, p["id"], auth.Viewer)
	if !ok {
		return
	}
	detail, err := git.StashDetail(r.Context(), p["sha"])
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, detail)
}

func (h *Handler) branchesDeleteHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	type reqBody struct {
		Items []gitservice.BranchDeleteItem `json:"items"`
	}
	itemSchema := httpjson.Schema{
		Name: "BranchDeleteItem",
		Fields: []httpjson.Field{
			stringField("name", true),
			field("local", httpjson.Bool, false, true),
			stringField("remote", false),
			stringField("remote_branch", false),
			field("force", httpjson.Bool, false, true),
		},
	}
	elem := httpjson.Field{Kind: httpjson.Struct, Schema: &itemSchema}
	req, ok := decode[reqBody](w, r, httpjson.Schema{
		Name: "BranchesDeleteReq",
		Fields: []httpjson.Field{
			{Name: "items", Kind: httpjson.Array, Required: true, Element: &elem},
		},
	})
	if !ok {
		return
	}
	if len(req.Items) == 0 {
		problem(w, r, invalid("no branches to delete"))
		return
	}
	if len(req.Items) > gitservice.BulkBranchDeleteMax {
		problem(w, r, invalid(fmt.Sprintf("at most %d branches per request", gitservice.BulkBranchDeleteMax)))
		return
	}

	lock := h.repoLock(p["id"])
	lock.Lock()
	locked := true
	defer func() {
		if locked {
			lock.Unlock()
		}
	}()
	repo, git, ok := h.repo(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}

	current, _ := git.CurrentBranch(r.Context())
	defaultBranch := git.DefaultBranch(r.Context())
	protected := gitservice.ProtectedBranchNames(current, defaultBranch)

	results := make([]gitservice.BranchDeleteResult, 0, len(req.Items))
	type remoteWant struct {
		idx    int
		remote string
		branch string
	}
	remoteWants := []remoteWant{}

	for _, item := range req.Items {
		name := strings.TrimSpace(item.Name)
		var remote *string
		if item.Remote != nil {
			if trimmed := strings.TrimSpace(*item.Remote); trimmed != "" {
				remote = &trimmed
			}
		}
		res := gitservice.BranchDeleteResult{Name: name, Remote: remote}
		wantLocal := item.Local == nil || *item.Local
		if name == "" || (!wantLocal && remote == nil) {
			msg := "nothing to delete"
			res.Error = &msg
			results = append(results, res)
			continue
		}
		rbTrim := ""
		if item.RemoteBranch != nil {
			rbTrim = strings.TrimSpace(*item.RemoteBranch)
		}
		if gitservice.IsQualifiedBranchRef(name) || (rbTrim != "" && gitservice.IsQualifiedBranchRef(rbTrim)) {
			msg := "give a branch name, not a ref"
			res.Error = &msg
			results = append(results, res)
			continue
		}
		idx := len(results)
		if wantLocal {
			if slices.Contains(protected, name) {
				msg := "the default branch is protected"
				if name == current {
					msg = "it is the checked-out branch"
				}
				res.Error = &msg
				results = append(results, res)
				continue
			}
			force := item.Force != nil && *item.Force
			if err := git.DeleteBranch(r.Context(), name, force); err != nil {
				msg := gitopsErrText(err)
				res.NeedsForce = strings.Contains(msg, "not fully merged")
				res.Error = &msg
				results = append(results, res)
				continue
			}
			res.LocalDeleted = true
		}
		if remote != nil {
			rb := name
			if rbTrim != "" {
				rb = rbTrim
			}
			remoteWants = append(remoteWants, remoteWant{idx: idx, remote: *remote, branch: rb})
		}
		results = append(results, res)
	}

	lock.Unlock()
	locked = false

	rlock := h.remoteLock(p["id"])
	rlock.Lock()
	defer rlock.Unlock()

	remoteProtected := gitservice.ProtectedBranchNames("", defaultBranch)
	tokenLoaded := false
	var cachedToken *gitservice.TransportCredential
	var cachedTokenErr error

	for _, rw := range remoteWants {
		if results[rw.idx].Error != nil {
			continue
		}
		if slices.Contains(remoteProtected, rw.branch) {
			msg := fmt.Sprintf("%s/%s is a protected default branch", rw.remote, rw.branch)
			results[rw.idx].Error = &msg
			continue
		}
		var tok *gitservice.TransportCredential
		if rw.remote == "origin" || sharesOriginHost(r, git, rw.remote) {
			if !tokenLoaded {
				cachedToken, cachedTokenErr = h.optionalToken(r, a, repo)
				tokenLoaded = true
			}
			if cachedTokenErr != nil {
				msg := gitopsErrText(cachedTokenErr)
				results[rw.idx].Error = &msg
				continue
			}
			tok = cachedToken
		}
		if _, err := git.DeleteRemoteBranch(r.Context(), rw.remote, rw.branch, tok); err != nil {
			msg := gitopsErrText(err)
			results[rw.idx].Error = &msg
			continue
		}
		results[rw.idx].RemoteDeleted = true
	}

	status, err := git.Status(h.lifecycle)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, gitservice.BranchDeleteResp{Results: results, Status: status})
}
