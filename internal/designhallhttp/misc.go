package designhallhttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/designhall"
	"otto/internal/httpjson"
)

func (h *Handler) search(w http.ResponseWriter, r *http.Request, a auth.Context) {
	q, ok := getQuery(w, r, artifactKeys)
	if !ok {
		return
	}
	f, e := h.filter(r, a, q, 50)
	if e != nil {
		problem(w, e)
		return
	}
	rows, e := h.o.Service.Store().Search(r.Context(), q["q"], f)
	if e != nil {
		problem(w, e)
		return
	}
	ids := []string{}
	for _, row := range rows {
		ids = append(ids, row.Artifact.ID)
	}
	counts, e := h.o.Service.Store().ReferenceCounts(r.Context(), ids)
	if e != nil {
		problem(w, e)
		return
	}
	type hit struct {
		Artifact       designhall.DesignArtifact `json:"artifact"`
		Snippet        string                    `json:"snippet"`
		Score          float64                   `json:"score"`
		ReferenceCount int64                     `json:"reference_count"`
		StoryIDs       []string                  `json:"story_ids"`
	}
	out := []hit{}
	for _, row := range rows {
		out = append(out, hit{row.Artifact, row.Snippet, row.Score, counts[row.Artifact.ID], row.Artifact.StoryIDs})
	}
	respond(w, 200, out)
}
func (h *Handler) signals(w http.ResponseWriter, r *http.Request, a auth.Context) {
	svc := h.o.Service
	ctx := r.Context()
	if readMethod(r) {
		q, ok := getQuery(w, r, "workspace_id artifact_id kind since limit")
		if !ok {
			return
		}
		var ws *[]string
		var e error
		if id := q.ptr("artifact_id"); id != nil {
			ar, err := h.artifact(r, a.EffectiveUser, *id, auth.Viewer)
			if err != nil {
				problem(w, err)
				return
			}
			v := []string{ar.WorkspaceID}
			ws = &v
		} else {
			ws, e = h.visible(r, a.EffectiveUser, q.ptr("workspace_id"))
			if e != nil {
				problem(w, e)
				return
			}
		}
		since, e := normTime(q.ptr("since"))
		if e != nil {
			problem(w, e)
			return
		}
		rows, e := svc.Store().ListSignals(ctx, ws, q.ptr("artifact_id"), q.ptr("kind"), since, q.num("limit", 200))
		finish(w, 200, rows, e)
		return
	}
	b, ok := decode(w, r, signalSchema, httpjson.DefaultBodyLimit)
	if !ok {
		return
	}
	ar, e := h.artifact(r, a.EffectiveUser, text(b, "artifact_id"), auth.Editor)
	if e != nil {
		problem(w, e)
		return
	}
	var payload *json.RawMessage
	if v := raw(b, "payload"); v != nil {
		payload = &v
	}
	out, e := svc.RecordSignal(ctx, ar, designhall.SignalInput{ArtifactID: ar.ID, Kind: text(b, "kind"), VersionID: str(b, "version_id"), ActorKind: str(b, "actor_kind"), SessionID: str(b, "session_id"), Payload: payload}, designhall.UserAuthor(a.EffectiveUser.ID))
	finish(w, 201, out, e)
}
func (h *Handler) admin(w http.ResponseWriter, r *http.Request, a auth.Context, path string) {
	svc := h.o.Service
	ctx := r.Context()
	switch path {
	case "/design/admin/import":
		out, e := svc.Import(ctx)
		finish(w, 200, out, e)
	case "/design/admin/storage":
		if !a.EffectiveUser.IsRoot {
			problem(w, forbidden("the design storage gauge is root-only"))
			return
		}
		v, e := svc.Storage(ctx)
		finish(w, 200, v, e)
	case "/design/admin/auto-tidy":
		b, ok := decode(w, r, autoSchema, httpjson.DefaultBodyLimit)
		if !ok {
			return
		}
		if !a.EffectiveUser.IsRoot {
			problem(w, forbidden("design auto-tidy is a root-only setting"))
			return
		}
		if e := svc.SetAutoTidy(ctx, flag(b, "enabled")); e != nil {
			problem(w, e)
			return
		}
		v, e := svc.Storage(ctx)
		finish(w, 200, v, e)
	case "/design/admin/prune":
		b, ok := decode(w, r, pruneSchema, httpjson.DefaultBodyLimit)
		if !ok {
			return
		}
		id := str(b, "artifact_id")
		if id != nil {
			if _, e := h.artifact(r, a.EffectiveUser, *id, auth.Admin); e != nil {
				problem(w, e)
				return
			}
		} else if !a.EffectiveUser.IsRoot {
			problem(w, forbidden("pruning the whole design library is root-only; pass artifact_id"))
			return
		}
		window := int64(600)
		if v := raw(b, "window_secs"); v != nil {
			_ = json.Unmarshal(v, &window)
		}
		v, e := svc.Prune(ctx, id, flag(b, "apply"), window)
		finish(w, 200, v, e)
	}
}
