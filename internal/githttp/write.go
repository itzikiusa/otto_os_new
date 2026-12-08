package githttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"strconv"
	"strings"
)

func (h *Handler) setCleanupBase(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	value, ok := decode[struct {
		Base *string `json:"base_branch"`
	}](w, r, httpjson.Schema{Name: "SetCleanupBaseReq", Fields: []httpjson.Field{stringField("base_branch", false)}})
	if !ok {
		return
	}
	_, git, ok := h.repo(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	if value.Base != nil {
		value.Base = trimOption(*value.Base)
	}
	if err := h.o.Store.SetCleanupBase(r.Context(), p["id"], value.Base); err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, map[string]any{"base_branch": value.Base, "resolved": git.ResolveCleanupBase(r.Context(), value.Base)})
}
func (h *Handler) writeLocal(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string, action string) {
	type pathsRequest struct {
		Paths []string `json:"paths"`
		Keep  bool     `json:"keep_staged"`
	}
	type commitRequest struct {
		Message string `json:"message"`
		Amend   bool   `json:"amend"`
		Sign    *bool  `json:"sign"`
	}
	type checkoutRequest struct {
		Branch    string `json:"branch"`
		Create    bool   `json:"create"`
		AutoStash bool   `json:"auto_stash"`
	}
	type shaRequest struct {
		SHA string `json:"sha"`
	}
	type branchRequest struct {
		Name       string  `json:"name"`
		Start      *string `json:"start_point"`
		Checkout   *bool   `json:"checkout"`
		From       string  `json:"from"`
		To         string  `json:"to"`
		Local      *bool   `json:"local"`
		Remote     *bool   `json:"remote"`
		Force      *bool   `json:"force"`
		RemoteName *string `json:"remote_name"`
	}
	type tagRequest struct {
		Name    string  `json:"name"`
		SHA     string  `json:"sha"`
		Message *string `json:"message"`
		Push    *bool   `json:"push"`
		Remote  *bool   `json:"remote"`
	}
	var paths pathsRequest
	var commit commitRequest
	var checkout checkoutRequest
	var sha shaRequest
	var branch branchRequest
	var tag tagRequest
	var hunk gitservice.StageHunkRequest
	var ok bool
	switch action {
	case "stage", "unstage", "discard":
		schema := pathsSchema("StagePathsReq")
		if action == "discard" {
			schema = pathsSchema("DiscardReq", boolField("keep_staged"))
		}
		paths, ok = decode[pathsRequest](w, r, schema)
	case "commit":
		commit, ok = decode[commitRequest](w, r, httpjson.Schema{Name: "CommitReq", Fields: []httpjson.Field{stringField("message", true), boolField("amend"), field("sign", httpjson.Bool, false, true)}})
	case "checkout":
		checkout, ok = decode[checkoutRequest](w, r, httpjson.Schema{Name: "CheckoutReq", Fields: []httpjson.Field{stringField("branch", true), boolField("create"), boolField("auto_stash")}})
		if ok && strings.TrimSpace(checkout.Branch) == "" {
			problem(w, r, invalid("branch must not be empty"))
			return
		}
	case "cherry-pick", "revert":
		sha, ok = decode[shaRequest](w, r, httpjson.Schema{Name: "CherryPickReq", Fields: []httpjson.Field{stringField("sha", true)}})
		if ok && strings.TrimSpace(sha.SHA) == "" {
			problem(w, r, invalid("sha must not be empty"))
			return
		}
	case "branch":
		branch, ok = decode[branchRequest](w, r, httpjson.Schema{Name: "CreateBranchReq", Fields: []httpjson.Field{stringField("name", true), stringField("start_point", false), field("checkout", httpjson.Bool, false, true)}})
	case "branch/rename":
		branch, ok = decode[branchRequest](w, r, httpjson.Schema{Name: "RenameBranchReq", Fields: []httpjson.Field{stringField("from", true), stringField("to", true)}})
	case "branch/delete":
		branch, ok = decode[branchRequest](w, r, httpjson.Schema{Name: "DeleteBranchReq", Fields: []httpjson.Field{stringField("name", true), field("local", httpjson.Bool, false, true), field("remote", httpjson.Bool, false, true), field("force", httpjson.Bool, false, true), stringField("remote_name", false)}})
	case "tag":
		tag, ok = decode[tagRequest](w, r, httpjson.Schema{Name: "CreateTagReq", Fields: []httpjson.Field{stringField("name", true), stringField("sha", true), stringField("message", false), field("push", httpjson.Bool, false, true)}})
	case "tag/delete":
		tag, ok = decode[tagRequest](w, r, httpjson.Schema{Name: "DeleteTagReq", Fields: []httpjson.Field{stringField("name", true), field("remote", httpjson.Bool, false, true)}})
	case "stage-hunk":
		index := httpjson.Field{Name: "hunk_index", Kind: httpjson.Usize, Required: true}
		element := httpjson.Field{Kind: httpjson.Usize}
		wire, valid := decode[wireHunkRequest](w, r, httpjson.Schema{Name: "StageHunkReq", Fields: []httpjson.Field{stringField("path", true), index, stringField("hunk_header", true), {Name: "fingerprint", Kind: httpjson.String, Default: true}, {Name: "lines", Kind: httpjson.Array, Nullable: true, Default: true, Element: &element}, {Name: "op", Kind: httpjson.Enum, Required: true, Variants: []string{"stage", "unstage", "discard"}}, {Name: "confirm", Kind: httpjson.Bool, Default: true}}})
		ok = valid
		if valid {
			hunk = wire.core()
		}

	}
	if !ok {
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
	var err error
	var result any
	switch action {
	case "stage":
		err = git.Stage(r.Context(), paths.Paths)
	case "unstage":
		err = git.Unstage(r.Context(), paths.Paths)
	case "discard":
		err = git.Discard(r.Context(), paths.Paths, paths.Keep)
	case "commit":
		var sha string
		sha, err = git.CommitSigned(r.Context(), commit.Message, commit.Amend, commit.Sign)
		result = map[string]string{"sha": sha}
	case "checkout":
		if checkout.AutoStash {
			_, err = git.CheckoutAutostash(r.Context(), strings.TrimSpace(checkout.Branch), checkout.Create)
		} else {
			err = git.Checkout(r.Context(), strings.TrimSpace(checkout.Branch), checkout.Create)
		}
	case "cherry-pick":
		err = git.CherryPick(r.Context(), strings.TrimSpace(sha.SHA))
	case "revert":
		err = git.Revert(r.Context(), strings.TrimSpace(sha.SHA))
	case "branch":
		name := strings.TrimSpace(branch.Name)
		if name == "" {
			err = invalid("branch name must not be empty")
		} else {
			if branch.Start != nil {
				branch.Start = trimOption(*branch.Start)
			}
			err = git.CreateBranch(r.Context(), name, branch.Start, branch.Checkout != nil && *branch.Checkout)
		}
	case "branch/rename":
		from, to := strings.TrimSpace(branch.From), strings.TrimSpace(branch.To)
		if from == "" || to == "" {
			err = invalid("from/to must not be empty")
		} else {
			err = git.RenameBranch(r.Context(), from, to)
		}
	case "branch/delete":
		name := strings.TrimSpace(branch.Name)
		local := branch.Local == nil || *branch.Local
		remote := branch.Remote != nil && *branch.Remote
		if name == "" {
			err = invalid("branch name must not be empty")
		} else if !local && !remote {
			err = invalid("nothing to delete (set local and/or remote)")
		} else {
			if local {
				current, currentErr := git.CurrentBranch(r.Context())
				if currentErr != nil {
					err = currentErr
				} else if current == name {
					err = invalid("cannot delete the checked-out branch '" + name + "'; switch branches first")
				} else {
					err = git.DeleteBranch(r.Context(), name, branch.Force != nil && *branch.Force)
				}
			}
			if err == nil && remote {
				remoteName := "origin"
				if branch.RemoteName != nil && strings.TrimSpace(*branch.RemoteName) != "" {
					remoteName = strings.TrimSpace(*branch.RemoteName)
				}
				var token *gitservice.TransportCredential
				if remoteName == "origin" || sharesOriginHost(r, git, remoteName) {
					token, err = h.optionalToken(r, a, repo)
				}
				if err == nil {
					_, err = git.DeleteRemoteBranch(r.Context(), remoteName, name, token)
				}
			}
		}
	case "tag":
		name, sha := strings.TrimSpace(tag.Name), strings.TrimSpace(tag.SHA)
		if name == "" {
			err = invalid("tag name must not be empty")
		} else if sha == "" {
			err = invalid("tag sha must not be empty")
		} else {
			if tag.Message != nil {
				tag.Message = trimOption(*tag.Message)
			}
			err = git.CreateTag(r.Context(), name, sha, tag.Message)
			if err == nil && tag.Push != nil && *tag.Push {
				var token *gitservice.TransportCredential
				token, err = h.optionalToken(r, a, repo)
				if err == nil {
					_, err = git.PushTag(r.Context(), name, token)
				}
			}
		}
	case "tag/delete":
		name := strings.TrimSpace(tag.Name)
		if name == "" {
			err = invalid("tag name must not be empty")
		} else {
			err = git.DeleteTag(r.Context(), name)
			if err == nil && tag.Remote != nil && *tag.Remote {
				var token *gitservice.TransportCredential
				token, err = h.optionalToken(r, a, repo)
				if err == nil {
					_, err = git.DeleteRemoteTag(r.Context(), name, token)
				}
			}
		}
	case "stage-hunk":
		result, err = git.HunkOperation(r.Context(), hunk)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	if result == nil {
		lock.Unlock()
		locked = false
		h.invalidate(p["id"])
		body, _, statusErr := h.statusBody(r.Context(), p["id"], git)
		if statusErr != nil {
			problem(w, r, statusErr)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(200)
		_, _ = w.Write(body)
		return
	}
	writeJSON(w, r, 200, result)
}
func (h *Handler) optionalToken(r *http.Request, a auth.Context, repo gitservice.Repo) (*gitservice.TransportCredential, error) {
	if repo.GitAccountID == nil {
		return nil, nil
	}
	account, err := h.o.Store.GetAccount(r.Context(), *repo.GitAccountID)
	if err != nil {
		return nil, err
	}
	if err := auth.AuthorizeOwner(account, a.EffectiveUser); err != nil {
		return nil, err
	}
	token, present, err := h.o.Secrets.Get(account.TokenRef)
	if err != nil || !present {
		return nil, err
	}
	credential, err := gitservice.NewTransportCredential(token, account, repo.RemoteURL)
	if err != nil {
		return nil, err
	}
	return &credential, nil
}
func sharesOriginHost(r *http.Request, git *gitservice.LocalGit, name string) bool {
	remotes, err := git.Remotes(r.Context())
	if err != nil {
		return false
	}
	var a, b *string
	for _, remote := range remotes {
		if remote.Name == "origin" {
			a = gitservice.RemoteHost(remote.PushURL)
		}
		if remote.Name == name {
			b = gitservice.RemoteHost(remote.PushURL)
		}
	}
	return a != nil && b != nil && *a == *b
}

// Preserve the source usize wire domain before the existing bounded patch
// builder's int indexes. Values beyond int's range are necessarily out of
// range for a128MiB patch; saturation reaches the same business guard.
type wireHunkRequest struct {
	gitservice.StageHunkRequest
	Index     uint64    `json:"hunk_index"`
	Selection *[]uint64 `json:"lines"`
}

func (w wireHunkRequest) core() gitservice.StageHunkRequest {
	out := w.StageHunkRequest
	maximum := uint64(^uint(0) >> 1)
	out.HunkIndex = int(min(w.Index, maximum))
	if w.Selection != nil {
		lines := make([]int, len(*w.Selection))
		for i, value := range *w.Selection {
			lines[i] = int(min(value, maximum))
		}
		out.Lines = &lines
	}
	return out
}
