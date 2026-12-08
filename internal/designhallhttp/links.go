package designhallhttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/designhall"
	"otto/internal/httpjson"
	"otto/internal/rustdebug"
	"sort"
	"strings"
)

type linkResponse struct {
	Links     []designhall.DesignLink     `json:"links"`
	Artifacts []designhall.DesignArtifact `json:"artifacts"`
}

func direction(q query) (bool, bool, error) {
	dir := "both"
	if p := q.ptr("dir"); p != nil {
		dir = *p
	}
	switch dir {
	case "out":
		return true, false, nil
	case "in":
		return false, true, nil
	case "both":
		return true, true, nil
	}
	return false, false, invalid("dir must be out|in|both, not " + rustdebug.Quote(dir))
}
func (h *Handler) links(w http.ResponseWriter, r *http.Request, a auth.Context, path string, p map[string]string) {
	svc := h.o.Service
	ctx := r.Context()
	id := p["id"]
	u := a.EffectiveUser
	if r.Method == "POST" {
		b, ok := decode(w, r, linkSchema, httpjson.DefaultBodyLimit)
		if !ok {
			return
		}
		ar, e := h.artifact(r, u, id, auth.Editor)
		if e != nil {
			problem(w, e)
			return
		}
		if text(b, "dst_kind") == "artifact" {
			if _, e = h.artifact(r, u, text(b, "dst_id"), auth.Viewer); e != nil {
				problem(w, e)
				return
			}
		}
		out, e := svc.CreateLink(ctx, ar, designhall.CreateLinkInput{Rel: text(b, "rel"), DstKind: text(b, "dst_kind"), DstID: text(b, "dst_id"), DstNode: str(b, "dst_node"), SrcNode: str(b, "src_node"), Policy: str(b, "policy"), PinnedVersionID: str(b, "pinned_version_id"), Meta: raw(b, "meta")}, designhall.UserAuthor(u.ID))
		finish(w, 201, out, e)
		return
	}
	if r.Method == "DELETE" {
		ar, e := h.artifact(r, u, id, auth.Editor)
		if e == nil {
			e = svc.DeleteLink(ctx, ar, p["link_id"])
		}
		finish(w, 204, nil, e)
		return
	}
	keys := "dir"
	if path == "/design/links" {
		keys += " artifact_ids"
	}
	q, ok := getQuery(w, r, keys)
	if !ok {
		return
	}
	if path != "/design/links" {
		if _, e := h.artifact(r, u, id, auth.Viewer); e != nil {
			problem(w, e)
			return
		}
	}
	out, in, e := direction(q)
	if e != nil {
		problem(w, e)
		return
	}
	ids := []string{}
	links := []designhall.DesignLink{}
	if path == "/design/links" {
		seen := map[string]bool{}
		for _, s := range strings.Split(q["artifact_ids"], ",") {
			s = strings.TrimSpace(s)
			if s != "" && !seen[s] {
				ids = append(ids, s)
				seen[s] = true
			}
		}
		sort.Strings(ids)
		if len(ids) == 0 {
			problem(w, invalid("artifact_ids (comma-separated) is required"))
			return
		}
		if len(ids) > 100 {
			problem(w, invalid("at most 100 artifact_ids per call"))
			return
		}
		rows, e := svc.Store().ArtifactsByIDs(ctx, ids)
		if e != nil {
			problem(w, e)
			return
		}
		ids = []string{}
		for _, ar := range rows {
			if h.o.Policy.workspace(ctx, u, ar.WorkspaceID, auth.Viewer) == nil {
				ids = append(ids, ar.ID)
			}
		}
		links, e = svc.Store().LinksTouching(ctx, ids, out, in)
		if e != nil {
			problem(w, e)
			return
		}
	} else {
		ids = []string{id}
		if out {
			rows, err := svc.Store().LinksOut(ctx, id)
			if err != nil {
				problem(w, err)
				return
			}
			links = append(links, rows...)
		}
		if in {
			rows, err := svc.Store().LinksIn(ctx, id)
			if err != nil {
				problem(w, err)
				return
			}
			links = append(links, rows...)
		}
	}
	selected := map[string]bool{}
	for _, v := range ids {
		selected[v] = true
	}
	other := map[string]bool{}
	for _, l := range links {
		if !selected[l.SrcArtifactID] {
			other[l.SrcArtifactID] = true
		}
		if l.DstKind == "artifact" && !selected[l.DstID] {
			other[l.DstID] = true
		}
	}
	more := []string{}
	for id := range other {
		more = append(more, id)
	}
	sort.Strings(more)
	rows, e := svc.Store().ArtifactsByIDs(ctx, more)
	if e != nil {
		problem(w, e)
		return
	}
	visible := []designhall.DesignArtifact{}
	cache := map[string]bool{}
	for _, ar := range rows {
		allowed, ok := cache[ar.WorkspaceID]
		if !ok {
			allowed = h.o.Policy.workspace(ctx, u, ar.WorkspaceID, auth.Viewer) == nil
			cache[ar.WorkspaceID] = allowed
		}
		if allowed {
			visible = append(visible, ar)
		}
	}
	respond(w, 200, linkResponse{links, visible})
}
