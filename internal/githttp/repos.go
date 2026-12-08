package githttp

import (
	"context"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"path/filepath"
	"strings"
)

func fillForge(repo gitservice.Repo) gitservice.Repo {
	if repo.RemoteURL != nil {
		forge := gitservice.Forge(*repo.RemoteURL)
		repo.Forge = &forge
	}
	return repo
}
func (h *Handler) listRepos(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	var repos []gitservice.Repo
	var err error
	if workspace := p["id"]; workspace != "" {
		if err := h.o.Policy.Workspace(r.Context(), a, workspace, auth.Viewer); err != nil {
			problem(w, r, err)
			return
		}
		repos, err = h.o.Store.ListRepos(r.Context(), workspace)
	} else {
		repos, err = h.o.Store.ListAllRepos(r.Context())
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	visible := []gitservice.Repo{}
	for _, repo := range repos {
		if p["id"] == "" && !a.EffectiveUser.IsRoot && h.o.Policy.Workspace(r.Context(), a, repo.WorkspaceID, auth.Viewer) != nil {
			continue
		}
		info, err := os.Stat(repo.Path)
		if err != nil || !info.IsDir() {
			continue
		}
		visible = append(visible, fillForge(repo))
	}
	writeJSON(w, r, 200, visible)
}

type addRequest struct {
	Path         *string `json:"path"`
	CloneURL     *string `json:"clone_url"`
	Name         *string `json:"name"`
	GitAccountID *string `json:"git_account_id"`
	CloneDir     *string `json:"clone_dir"`
}

func (h *Handler) addRepo(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	schema := httpjson.Schema{Name: "AddRepoReq", Fields: []httpjson.Field{stringField("path", false), stringField("clone_url", false), stringField("name", false), stringField("git_account_id", false), stringField("clone_dir", false)}}
	value, ok := decode[addRequest](w, r, schema)
	if !ok {
		return
	}
	if err := h.o.Policy.Workspace(r.Context(), a, p["id"], auth.Editor); err != nil {
		problem(w, r, err)
		return
	}
	if (value.Path == nil) == (value.CloneURL == nil) {
		problem(w, r, invalid("provide exactly one of path | clone_url"))
		return
	}
	var repo gitservice.Repo
	var err error
	if value.Path != nil {
		repo, err = h.registerRepo(r.Context(), a, p["id"], *value.Path, value)
	} else {
		repo, err = h.cloneRepo(r.Context(), a, p["id"], *value.CloneURL, value)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, fillForge(repo))
}
func (h *Handler) detectRepo(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	value, ok := decode[struct {
		Path string `json:"path"`
	}](w, r, httpjson.Schema{Name: "DetectRepoReq", Fields: []httpjson.Field{stringField("path", true)}})
	if !ok {
		return
	}
	if err := h.o.Policy.Workspace(r.Context(), a, p["id"], auth.Editor); err != nil {
		problem(w, r, err)
		return
	}
	if strings.TrimSpace(value.Path) == "" {
		problem(w, r, invalid("path must not be empty"))
		return
	}
	repo, err := h.registerRepo(r.Context(), a, p["id"], value.Path, addRequest{})
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, fillForge(repo))
}
func (h *Handler) registerRepo(ctx context.Context, a auth.Context, workspace, path string, req addRequest) (gitservice.Repo, error) {
	options := h.o.LocalOptions
	options.Lifecycle = h.lifecycle
	local := gitservice.New(path, options)
	defer local.Close()
	top, err := local.Toplevel(ctx)
	if err != nil {
		return gitservice.Repo{}, invalid("not a git repository: " + path)
	}
	existing, err := h.o.Store.ListRepos(ctx, workspace)
	if err != nil {
		return gitservice.Repo{}, err
	}
	for _, repo := range existing {
		if repo.Path == top {
			refreshed, err := h.refreshRemote(ctx, repo)
			if err != nil {
				return gitservice.Repo{}, err
			}
			if req.GitAccountID != nil {
				accountID, err := h.resolveAccount(ctx, a, req.GitAccountID, refreshed.Provider, refreshed.RemoteURL)
				if err != nil {
					return gitservice.Repo{}, err
				}
				return h.o.Store.SetRepoAccount(ctx, refreshed.ID, accountID)
			}
			return refreshed, nil
		}
	}
	root := gitservice.New(top, options)
	defer root.Close()
	remote := root.RemoteURL(ctx)
	var provider *string
	if remote != nil {
		if kind, _, ok := gitservice.DetectRemote(*remote); ok {
			provider = &kind
		}
	}
	account, err := h.resolveAccount(ctx, a, req.GitAccountID, provider, remote)
	if err != nil {
		return gitservice.Repo{}, err
	}
	name := filepath.Base(top)
	if req.Name != nil {
		name = *req.Name
	}
	if name == "." || name == string(os.PathSeparator) {
		return gitservice.Repo{}, invalid("cannot derive repo name from path")
	}
	return h.o.Store.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: workspace, Name: name, Path: top, RemoteURL: remote, Provider: provider, GitAccountID: account})
}
func (h *Handler) resolveAccount(ctx context.Context, a auth.Context, explicit, provider, remote *string) (*string, error) {
	return gitservice.ResolveAccount(ctx, h.o.Store, a.EffectiveUser, explicit, provider, remote)
}
func pickAccount(accounts []gitservice.Account, provider string, owner *string) *gitservice.Account {
	return gitservice.PickAccount(accounts, provider, owner)
}
func (h *Handler) refreshRemote(ctx context.Context, repo gitservice.Repo) (gitservice.Repo, error) {
	return gitservice.RefreshRepoRemote(ctx, h.o.Store, repo, h.local(repo, false).RemoteURL(ctx))
}
func stringEqual(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
func (h *Handler) updateRepo(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	value, ok := decode[struct {
		Account *string `json:"git_account_id"`
	}](w, r, httpjson.Schema{Name: "UpdateRepoReq", Fields: []httpjson.Field{stringField("git_account_id", false)}})
	if !ok {
		return
	}
	repo, _, ok := h.repo(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	repo, err := h.refreshRemote(r.Context(), repo)
	if err != nil {
		problem(w, r, err)
		return
	}
	if value.Account != nil {
		account, err := h.o.Store.GetAccount(r.Context(), *value.Account)
		if err != nil {
			problem(w, r, err)
			return
		}
		if err := auth.AuthorizeOwner(account, a.EffectiveUser); err != nil {
			problem(w, r, err)
			return
		}
		if repo.Provider == nil {
			problem(w, r, invalid("repo has no supported remote — add an origin on a supported host first"))
			return
		}
		if *repo.Provider != account.Provider {
			problem(w, r, invalid("repo remote is "+*repo.Provider+" but the account is "+account.Provider))
			return
		}
	}
	updated, err := h.o.Store.SetRepoAccount(r.Context(), repo.ID, value.Account)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, fillForge(updated))
}
func (h *Handler) deleteRepo(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	repo, _, ok := h.repo(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	if err := h.o.Store.DeleteRepo(r.Context(), repo.ID); err != nil {
		problem(w, r, err)
		return
	}
	h.mu.Lock()
	delete(h.status, repo.ID)
	delete(h.generation, repo.ID)
	delete(h.statusTouched, repo.ID)
	delete(h.statusDuration, repo.ID)
	delete(h.fetchDone, repo.ID)
	delete(h.locks, repo.ID)
	h.mu.Unlock()
	h.watchers.Forget(repo.ID)
	w.WriteHeader(204)
}
func (h *Handler) cloneRepo(ctx context.Context, a auth.Context, workspace, remoteURL string, req addRequest) (gitservice.Repo, error) {
	if err := gitservice.ValidateRemoteURL(remoteURL); err != nil {
		return gitservice.Repo{}, err
	}
	ws, err := h.o.Workspaces.Get(ctx, workspace)
	if err != nil {
		return gitservice.Repo{}, err
	}
	name := ""
	if req.Name != nil {
		name = *req.Name
	} else {
		tail := strings.TrimRight(remoteURL, "/")
		at := strings.LastIndexAny(tail, "/:")
		name = strings.TrimSuffix(tail[at+1:], ".git")
	}
	if name == "" {
		return gitservice.Repo{}, invalid("cannot derive repo name from clone url")
	}
	base := ws.RootPath
	if req.CloneDir != nil && strings.TrimSpace(*req.CloneDir) != "" {
		base = strings.TrimSpace(*req.CloneDir)
		if strings.HasPrefix(base, "~") {
			if base != "~" && !strings.HasPrefix(base, "~/") {
				return gitservice.Repo{}, invalid("~user paths are not supported")
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return gitservice.Repo{}, invalid(err.Error())
			}
			base = home + strings.TrimPrefix(base, "~")
		}
	}
	_ = os.MkdirAll(base, 0700)
	destination := filepath.Join(base, name)
	if filepath.IsAbs(name) {
		destination = name
	}
	if _, err := os.Stat(destination); err == nil {
		return gitservice.Repo{}, core.Error{Kind: core.Conflict, Detail: "destination already exists: " + destination}
	}
	var provider *string
	if kind, _, ok := gitservice.DetectRemote(remoteURL); ok {
		provider = &kind
	}
	remote := remoteURL
	accountID, err := h.resolveAccount(ctx, a, req.GitAccountID, provider, &remote)
	if err != nil {
		return gitservice.Repo{}, err
	}
	repo, err := h.o.Store.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: workspace, Name: name, Path: destination, RemoteURL: &remote, Provider: provider, GitAccountID: accountID})
	if err != nil {
		return repo, err
	}
	var credential *gitservice.TransportCredential
	if accountID != nil {
		account, err := h.o.Store.GetAccount(ctx, *accountID)
		if err != nil {
			return repo, err
		}
		token, present, err := h.o.Secrets.Get(account.TokenRef)
		if err != nil {
			return repo, err
		}
		if present {
			value, err := gitservice.NewTransportCredential(token, account, &remote)
			if err != nil {
				return repo, err
			}
			credential = &value
		}
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return repo, core.Error{Kind: core.Conflict, Detail: "git service is shutting down"}
	}
	h.tasks.Add(1)
	h.mu.Unlock()
	go func() {
		defer h.tasks.Done()
		h.notice("info", "Clone started", "Cloning "+name+" from "+gitservice.StripURLUserinfo(remoteURL))
		options := h.o.LocalOptions
		options.Lifecycle = h.lifecycle
		clone := gitservice.New(base, options)
		defer clone.Close()
		err := clone.Clone(h.lifecycle, remoteURL, destination, credential, nil)
		if err == nil {
			h.notice("info", "Clone finished", name+" is ready")
		} else {
			h.notice("error", "Clone failed", name+": "+err.Error())
			if _, missing := os.Stat(destination); os.IsNotExist(missing) {
				_ = h.o.Store.DeleteRepo(context.WithoutCancel(h.lifecycle), repo.ID)
			}
		}
	}()
	return repo, nil
}
func (h *Handler) notice(level, title, body string) {
	_, _ = h.o.Events.Publish(events.Notice{Level: level, Title: title, Body: body})
}
