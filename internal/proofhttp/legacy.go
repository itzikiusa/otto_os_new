package proofhttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"strings"
)

func (h *Handler) legacyGet(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	workspace, err := h.o.Legacy.WorkspaceForReview(r.Context(), params["review_id"])
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = h.check(r.Context(), a, workspace, auth.Viewer); err != nil {
		problem(w, r, err)
		return
	}
	pack, err := h.o.Legacy.Assemble(r.Context(), params["review_id"], workspace)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, pack)
}
func (h *Handler) legacyExport(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	fields, ok := httpjson.OptionalDecode(w, r, httpjson.Schema{Name: "ExportReq", Fields: []httpjson.Field{{Name: "format", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "keep_last", Kind: httpjson.Uint32, Nullable: true, Default: true}}})
	if !ok {
		return
	}
	workspace, err := h.o.Legacy.WorkspaceForReview(r.Context(), params["review_id"])
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = h.check(r.Context(), a, workspace, auth.Editor); err != nil {
		problem(w, r, err)
		return
	}
	var keep *uint32
	if raw := fields["keep_last"]; len(raw) > 0 && string(raw) != "null" {
		var n uint32
		_ = json.Unmarshal(raw, &n)
		keep = &n
	}
	// Source actor_label preserves a nonblank display name, else stable ID.
	who := a.EffectiveUser.DisplayName
	if strings.TrimSpace(who) == "" {
		who = a.EffectiveUser.ID
	}
	exported, err := h.o.Legacy.Export(r.Context(), params["review_id"], workspace, who, keep)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, exported)
}
