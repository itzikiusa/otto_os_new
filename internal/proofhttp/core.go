package proofhttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"strconv"
	"strings"
)

func (h *Handler) packResponse(ctx context.Context, p proof.Pack) (PackResponse, error) {
	arts, err := h.repo.ListArtifactsMeta(ctx, p.ID)
	if err != nil {
		return PackResponse{}, err
	}
	return PackResponse{p, proof.ComputeBadges(p, arts), uint32(len(arts))}, nil
}
func (h *Handler) respondPack(w http.ResponseWriter, r *http.Request, p proof.Pack) {
	out, err := h.packResponse(r.Context(), p)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, out)
}
func (h *Handler) list(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	values, ok := sourceQuery(w, r, map[string]queryKind{"status": queryString, "work_item_kind": queryString, "work_item_id": queryString, "limit": queryU32, "cursor": queryString, "include_archived": queryBool})
	if !ok {
		return
	}
	if err := h.check(r.Context(), a, params["id"], auth.Viewer); err != nil {
		problem(w, r, err)
		return
	}
	filter := proof.PackFilter{}
	for key, target := range map[string]**string{"status": &filter.Status, "work_item_kind": &filter.Kind, "work_item_id": &filter.WorkItemID} {
		if values.Has(key) {
			value := values.Get(key)
			*target = &value
		}
	}
	if values.Has("limit") {
		v, _ := strconv.ParseUint(strings.TrimPrefix(values.Get("limit"), "+"), 10, 32)
		size := uint32(min(max(v, 1), 500))
		filter.Limit = &size
	}
	if values.Has("cursor") {
		cursor, err := decodeCursor(values.Get("cursor"))
		if err != nil {
			problem(w, r, err)
			return
		}
		filter.After = &cursor
	}
	if values.Has("include_archived") {
		v := values.Get("include_archived")
		filter.IncludeArchived = v == "true"
	}
	packs, next, err := h.repo.ListPacksPage(r.Context(), params["id"], filter)
	if err != nil {
		problem(w, r, err)
		return
	}
	ids := []string{}
	for _, p := range packs {
		ids = append(ids, p.ID)
	}
	artifacts, err := h.repo.ArtifactsMetaForPacks(r.Context(), ids)
	if err != nil {
		problem(w, r, err)
		return
	}
	out := make([]PackResponse, 0, len(packs))
	for _, p := range packs {
		arts := artifacts[p.ID]
		out = append(out, PackResponse{p, proof.ComputeBadges(p, arts), uint32(len(arts))})
	}
	if next != nil {
		w.Header().Set("x-next-cursor", encodeCursor(*next))
	}
	writeJSON(w, r, 200, out)
}
func (h *Handler) detail(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	pack, err := h.packFor(r.Context(), a, params["id"], auth.Viewer)
	if err != nil {
		problem(w, r, err)
		return
	}
	previews, err := h.repo.ListArtifactsPreview(r.Context(), pack.ID, proof.PreviewCap+1)
	if err != nil {
		problem(w, r, err)
		return
	}
	arts := make([]proof.Artifact, 0, len(previews))
	views := make([]ArtifactView, 0, len(previews))
	for _, v := range previews {
		arts = append(arts, v.Artifact)
		views = append(views, artifactView(v.Artifact, v.ContentLen))
	}
	children, err := h.repo.ListChildren(r.Context(), pack.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	ids := []string{}
	for _, p := range children {
		ids = append(ids, p.ID)
	}
	childArts, err := h.repo.ArtifactsMetaForPacks(r.Context(), ids)
	if err != nil {
		problem(w, r, err)
		return
	}
	childViews := make([]PackResponse, 0, len(children))
	for _, p := range children {
		childViews = append(childViews, PackResponse{p, proof.ComputeBadges(p, childArts[p.ID]), uint32(len(childArts[p.ID]))})
	}
	snapshots, err := h.repo.ListSnapshots(r.Context(), pack.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	metas := make([]SnapshotMeta, 0, len(snapshots))
	for _, s := range snapshots {
		metas = append(metas, snapshotMeta(s))
	}
	writeJSON(w, r, 200, DetailResponse{pack, proof.ComputeBadges(pack, arts), views, childViews, proof.ComputeDoneContract(pack, arts, h.o.Service.PolicyForPack(r.Context(), pack)), metas})
}
func text(v map[string]json.RawMessage, key string) string {
	p := httpjson.StringField(v, key)
	if p == nil {
		return ""
	}
	return *p
}
func (h *Handler) create(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "CreateProofPackReq", Fields: []httpjson.Field{{Name: "work_item_kind", Kind: httpjson.String, Required: true}, {Name: "work_item_id", Kind: httpjson.String, Required: true}, {Name: "title", Kind: httpjson.String, Nullable: true}, {Name: "parent_pack_id", Kind: httpjson.String, Nullable: true}, {Name: "repo_id", Kind: httpjson.String, Nullable: true, Default: true}}})
	if !ok {
		return
	}
	if err := h.check(r.Context(), a, params["id"], auth.Editor); err != nil {
		problem(w, r, err)
		return
	}
	kind := proof.WorkItemKind(text(fields, "work_item_kind"))
	if !kind.Valid() {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown work item kind '%s'", kind)})
		return
	}
	existing, err := h.repo.FindByWorkItem(r.Context(), kind, text(fields, "work_item_id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	var pack proof.Pack
	if existing != nil {
		pack = *existing
	} else {
		pack, err = h.repo.CreatePack(r.Context(), params["id"], kind, text(fields, "work_item_id"), text(fields, "title"), a.EffectiveUser.ID, httpjson.StringField(fields, "parent_pack_id"))
		if err != nil {
			problem(w, r, err)
			return
		}
	}
	if repo := httpjson.StringField(fields, "repo_id"); repo != nil && (pack.RepoID == nil || *pack.RepoID != *repo) {
		if err = h.repo.SetRepoLink(r.Context(), pack.ID, repo, nil); err != nil {
			problem(w, r, err)
			return
		}
	}
	pack, err = h.o.Service.RecomputeAndEmit(r.Context(), pack.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	h.respondPack(w, r, pack)
}
func (h *Handler) addArtifact(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "AddArtifactReq", Fields: []httpjson.Field{{Name: "kind", Kind: httpjson.String, Required: true}, {Name: "title", Kind: httpjson.String, Required: true}, {Name: "content", Kind: httpjson.String, Nullable: true}, {Name: "content_url", Kind: httpjson.String, Nullable: true}, {Name: "status", Kind: httpjson.String, Nullable: true}, {Name: "metadata", Kind: httpjson.Value, Nullable: true}}})
	if !ok {
		return
	}
	pack, err := h.packFor(r.Context(), a, params["id"], auth.Editor)
	if err != nil {
		problem(w, r, err)
		return
	}
	kind := proof.ArtifactKind(text(fields, "kind"))
	if !kind.Valid() {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown artifact kind '%s'", kind)})
		return
	}
	status := proof.ArtifactStatus(text(fields, "status"))
	if !status.Valid() {
		status = proof.ArtifactInfo
	}
	var metadata any = orderedjson.New()
	if raw := fields["metadata"]; len(raw) > 0 && string(raw) != "null" {
		metadata, err = orderedjson.Decode(raw)
		if err != nil {
			problem(w, r, err)
			return
		}
	}
	_, err = h.o.Service.AddContentArtifact(r.Context(), pack, kind, text(fields, "title"), httpjson.StringField(fields, "content"), httpjson.StringField(fields, "content_url"), status, metadata, a.EffectiveUser.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	pack, err = h.o.Service.RecomputeAndEmit(r.Context(), pack.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	h.respondPack(w, r, pack)
}
