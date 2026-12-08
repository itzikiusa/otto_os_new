package proofhttp

import (
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"strings"
)

func (h *Handler) patch(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "PatchReq", Fields: []httpjson.Field{{Name: "title", Kind: httpjson.String, Nullable: true}, {Name: "summary", Kind: httpjson.String, Nullable: true}}})
	if !ok {
		return
	}
	pack, err := h.packFor(r.Context(), a, params["id"], auth.Editor)
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = h.repo.UpdateMeta(r.Context(), pack.ID, httpjson.StringField(fields, "title"), httpjson.StringField(fields, "summary")); err != nil {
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
func (h *Handler) remove(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	pack, err := h.packFor(r.Context(), a, params["id"], auth.Editor)
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = h.repo.DeletePack(r.Context(), pack.ID); err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, map[string]bool{"ok": true})
}
func (h *Handler) removeArtifact(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	art, err := h.repo.GetArtifact(r.Context(), params["id"])
	if err != nil {
		problem(w, r, err)
		return
	}
	pack, err := h.packFor(r.Context(), a, art.ProofPackID, auth.Editor)
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = h.repo.DeleteArtifact(r.Context(), art.ID); err != nil {
		problem(w, r, err)
		return
	}
	_, _ = h.o.Service.RecomputeAndEmit(r.Context(), pack.ID)
	writeJSON(w, r, 200, map[string]bool{"ok": true})
}
func (h *Handler) content(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	art, err := h.repo.GetArtifact(r.Context(), params["id"])
	if err != nil {
		problem(w, r, err)
		return
	}
	if _, err = h.packFor(r.Context(), a, art.ProofPackID, auth.Viewer); err != nil {
		problem(w, r, err)
		return
	}
	ref := metadataString(art, "ref_kind")
	if ref == "" {
		ref = "inline"
	}
	writeJSON(w, r, 200, map[string]any{"content": art.ContentRef, "ref_kind": ref, "kind": art.Kind, "status": art.Status, "metadata": art.Metadata})
}
func (h *Handler) waive(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "WaiveReq", Fields: []httpjson.Field{{Name: "reason", Kind: httpjson.String, Required: true}}})
	if !ok {
		return
	}
	reason := strings.TrimSpace(text(fields, "reason"))
	if len(reason) < 10 {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "a waiver reason of at least 10 characters is required"})
		return
	}
	role := auth.Editor
	if strings.EqualFold(os.Getenv("OTTO_PROOF_WAIVER_MIN_ROLE"), "admin") {
		role = auth.Admin
	}
	pack, err := h.packFor(r.Context(), a, params["id"], role)
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = h.repo.Waive(r.Context(), pack.ID, a.EffectiveUser.ID, reason); err != nil {
		problem(w, r, err)
		return
	}
	body := "Proof requirement waived by " + a.EffectiveUser.ID + ": " + reason
	metadata := orderedjson.New()
	metadata.Set("kind", "waiver")
	metadata.Set("approver", a.EffectiveUser.ID)
	metadata.Set("reason", reason)
	_, _ = h.o.Service.AddContentArtifact(r.Context(), pack, proof.ArtifactApproval, "Proof waived", &body, nil, proof.ArtifactPassed, metadata, a.EffectiveUser.ID)
	pack, err = h.o.Service.RecomputeAndEmit(r.Context(), pack.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	h.respondPack(w, r, pack)
}
