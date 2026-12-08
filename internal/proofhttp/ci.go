package proofhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/mcp/caller"
)

func (h *Handler) ciRefresh(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "CiRefreshReq", Fields: []httpjson.Field{{Name: "repo_id", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "pr_number", Kind: httpjson.Int64, Nullable: true, Default: true}}})
	if !ok {
		return
	}
	pack, err := h.packFor(r.Context(), a, params["id"], auth.Editor)
	if err != nil {
		problem(w, r, err)
		return
	}
	repoID := httpjson.StringField(fields, "repo_id")
	if repoID == nil {
		repoID = pack.RepoID
	}
	if repoID == nil {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "no repo linked to this pack"})
		return
	}
	pr := pack.PRNumber
	if raw := fields["pr_number"]; len(raw) > 0 && string(raw) != "null" {
		var n int64
		_ = json.Unmarshal(raw, &n)
		pr = &n
	}
	if pr == nil {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "no PR number linked to this pack"})
		return
	}
	repo, err := h.git.GetRepo(r.Context(), *repoID)
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = h.check(r.Context(), a, repo.WorkspaceID, auth.Editor); err != nil {
		problem(w, r, err)
		return
	}
	ci, err := h.git.FetchPRCIStatus(r.Context(), a, *repoID, uint64(*pr), caller.IsHuman(a), func(ctx context.Context, actor auth.Context, workspace string) error {
		return h.check(ctx, actor, workspace, auth.Editor)
	})
	if err != nil {
		problem(w, r, err)
		return
	}
	_ = h.repo.SetRepoLink(r.Context(), pack.ID, repoID, pr)
	if err = h.o.Service.RecordCIArtifact(r.Context(), pack, ci); err != nil {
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
