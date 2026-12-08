package designhallhttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/designhall"
	"otto/internal/serdejson"
)

const contentCap = 40 * 1024 * 1024

func (h *Handler) artifacts(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	svc := h.o.Service
	ctx := r.Context()
	u := a.EffectiveUser
	if id == "" {
		if readMethod(r) {
			q, ok := getQuery(w, r, artifactKeys)
			if !ok {
				return
			}
			f, e := h.filter(r, a, q, 100)
			if e != nil {
				problem(w, e)
				return
			}
			rows, e := svc.Store().ListArtifacts(ctx, f)
			if e == nil && int64(len(rows)) >= f.EffectiveLimit() && len(rows) > 0 {
				w.Header().Set("X-Next-Cursor", designhall.ArtifactCursor(rows[len(rows)-1]))
			}
			finish(w, 200, rows, e)
			return
		}
		b, ok := decode(w, r, createSchema, contentCap)
		if !ok {
			return
		}
		ws := text(b, "workspace_id")
		if e := h.o.Policy.workspace(ctx, u, ws, auth.Editor); e != nil {
			problem(w, e)
			return
		}
		bytes, e := designhall.DecodeContent(str(b, "content"), str(b, "content_b64"))
		if e != nil {
			problem(w, e)
			return
		}
		if bytes != nil {
			if e = h.o.Validator.ValidateContent(text(b, "format"), bytes); e != nil {
				problem(w, e)
				return
			}
		}
		var fork *designhall.ForkFrom
		if v := raw(b, "derived_from"); v != nil {
			f, _ := serdejson.Parse(v, forkSchema)
			fork = &designhall.ForkFrom{ArtifactID: text(f, "artifact_id"), VersionID: str(f, "version_id")}
			if _, e = h.artifact(r, u, fork.ArtifactID, auth.Viewer); e != nil {
				problem(w, e)
				return
			}
		}
		if e = h.story(r, str(b, "story_id")); e != nil {
			problem(w, e)
			return
		}
		author, e := designhall.AuthorFromRequest(u.ID, str(b, "author_kind"), str(b, "session_id"))
		if e != nil {
			problem(w, e)
			return
		}
		tags := []string{}
		if t := stringsField(b, "tags"); t != nil {
			tags = *t
		}
		saved, e := svc.CreateArtifact(ctx, designhall.CreateInput{WorkspaceID: ws, ProjectID: str(b, "project_id"), Studio: str(b, "studio"), Format: text(b, "format"), Title: text(b, "title"), Tags: tags, Meta: raw(b, "meta"), Content: bytes, StoryID: str(b, "story_id"), DerivedFrom: fork, CreatedBy: u.ID, Author: author, Message: str(b, "message"), Validate: true})
		finish(w, 201, saved, e)
		return
	}
	if readMethod(r) {
		q, ok := getQuery(w, r, "content version")
		if !ok {
			return
		}
		ar, e := h.artifact(r, u, id, auth.Viewer)
		if e != nil {
			problem(w, e)
			return
		}
		d, e := svc.Detail(ctx, ar)
		if e == nil && (q.yes("content") || q.ptr("version") != nil) {
			d, e = svc.WithContent(ctx, d, q.ptr("version"))
		}
		finish(w, 200, d, e)
		return
	}
	if r.Method == "DELETE" {
		q, ok := getQuery(w, r, "hard")
		if !ok {
			return
		}
		role := auth.Editor
		if q.yes("hard") {
			role = auth.Admin
		}
		if _, e := h.artifact(r, u, id, role); e != nil {
			problem(w, e)
			return
		}
		var e error
		if q.yes("hard") {
			e = svc.HardDelete(ctx, id)
		} else {
			status := "archived"
			_, e = svc.UpdateMeta(ctx, id, designhall.UpdateArtifactInput{Status: &status}, designhall.UserAuthor(u.ID))
		}
		finish(w, 204, nil, e)
		return
	}
	b, ok := decode(w, r, updateSchema, 4*1024*1024)
	if !ok {
		return
	}
	if _, e := h.artifact(r, u, id, auth.Editor); e != nil {
		problem(w, e)
		return
	}
	var m *jsonRaw
	if v := raw(b, "meta"); v != nil {
		m = &v
	}
	out, e := svc.UpdateMeta(ctx, id, designhall.UpdateArtifactInput{Title: str(b, "title"), ProjectID: str(b, "project_id"), Studio: str(b, "studio"), Status: str(b, "status"), Tags: stringsField(b, "tags"), Meta: m, ThumbB64: str(b, "thumb_b64")}, designhall.UserAuthor(u.ID))
	finish(w, 200, out, e)
}
