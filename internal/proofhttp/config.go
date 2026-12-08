package proofhttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/mcp/caller"
	"otto/internal/proof"
)

type RepoConfigResponse struct {
	RepoID string `json:"repo_id"`
	proof.RepoProofConfig
}

func (h *Handler) getConfig(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	repo, err := h.git.GetRepo(r.Context(), params["id"])
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = h.check(r.Context(), a, repo.WorkspaceID, auth.Viewer); err != nil {
		problem(w, r, err)
		return
	}
	config, err := h.repo.RepoProofConfig(r.Context(), repo.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, RepoConfigResponse{repo.ID, config})
}
func (h *Handler) putConfig(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	fields, ok := httpjson.Decode(w, r, proof.RepoConfigSchema())
	if !ok {
		return
	}
	repo, err := h.git.GetRepo(r.Context(), params["id"])
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = h.check(r.Context(), a, repo.WorkspaceID, auth.Editor); err != nil {
		problem(w, r, err)
		return
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		problem(w, r, err)
		return
	}
	var config proof.RepoProofConfig
	if err = json.Unmarshal(raw, &config); err != nil {
		problem(w, r, err)
		return
	}
	if err = h.repo.SetRepoProofConfig(r.Context(), repo.ID, config); err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, RepoConfigResponse{repo.ID, config})
}
func (h *Handler) prCheck(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "PrCheckReq", Fields: []httpjson.Field{{Name: "title", Kind: httpjson.String, Required: true}, {Name: "description", Kind: httpjson.String, Required: true}, {Name: "base", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "cwd", Kind: httpjson.String, Nullable: true, Default: true}}})
	if !ok {
		return
	}
	pack, err := h.packFor(r.Context(), a, params["id"], auth.Editor)
	if err != nil {
		problem(w, r, err)
		return
	}
	var git proof.GitRepoReader
	if cwd := httpjson.StringField(fields, "cwd"); cwd != nil {
		var closeGit func()
		git, closeGit, err = h.git.OpenRepoReader(r.Context(), *cwd, caller.IsHuman(a))
		if err != nil {
			problem(w, r, err)
			return
		}
		if closeGit != nil {
			defer closeGit()
		}
	}
	if _, err = h.o.Service.RunPRCheckFrom(r.Context(), pack, text(fields, "title"), text(fields, "description"), httpjson.StringField(fields, "base"), git, a.EffectiveUser.ID); err != nil {
		problem(w, r, err)
		return
	}
	pack, err = h.repo.GetPack(r.Context(), pack.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	h.respondPack(w, r, pack)
}
