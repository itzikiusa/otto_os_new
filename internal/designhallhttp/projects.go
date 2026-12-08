package designhallhttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/designhall"
	"otto/internal/httpjson"
	"strings"
)

func take(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
func patchOpt(old, patch *string) *string {
	if patch == nil {
		return old
	}
	s := strings.TrimSpace(*patch)
	if s == "" {
		return nil
	}
	return &s
}
func (h *Handler) story(r *http.Request, id *string) error {
	if id == nil {
		return nil
	}
	ws, e := h.o.Service.Store().StoryWorkspace(r.Context(), *id)
	if e != nil {
		return e
	}
	if ws == nil {
		return notFound("product story " + *id)
	}
	return nil
}
func (h *Handler) projects(w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	svc := h.o.Service
	ctx := r.Context()
	u := a.EffectiveUser
	if id == "" {
		if readMethod(r) {
			q, ok := getQuery(w, r, "workspace_id include_archived")
			if !ok {
				return
			}
			v, e := h.visible(r, u, q.ptr("workspace_id"))
			if e != nil {
				problem(w, e)
				return
			}
			rows, e := svc.Store().ListProjects(ctx, v, q.yes("include_archived"))
			finish(w, 200, rows, e)
			return
		}
		b, ok := decode(w, r, createProjectSchema, httpjson.DefaultBodyLimit)
		if !ok {
			return
		}
		ws := text(b, "workspace_id")
		if e := h.o.Policy.workspace(ctx, u, ws, auth.Editor); e != nil {
			problem(w, e)
			return
		}
		name, e := designhall.CleanTitle(text(b, "name"))
		if e != nil {
			problem(w, e)
			return
		}
		if e = h.story(r, str(b, "epic_story_id")); e != nil {
			problem(w, e)
			return
		}
		if k := str(b, "brand_kit_id"); k != nil {
			kit, e := svc.Store().RequireArtifact(ctx, *k)
			if e != nil {
				problem(w, e)
				return
			}
			if kit.WorkspaceID != ws {
				problem(w, invalid("the brand kit belongs to another workspace"))
				return
			}
		}
		meta, e := designhall.BoundJSON(raw(b, "meta"), 32768, "meta")
		if e != nil {
			problem(w, e)
			return
		}
		p, e := svc.Store().CreateProject(ctx, designhall.NewProject{WorkspaceID: ws, Name: name, Description: take(text(b, "description"), 4000), EpicStoryID: str(b, "epic_story_id"), SwarmProjectID: str(b, "swarm_project_id"), BrandKitID: str(b, "brand_kit_id"), Meta: meta, CreatedBy: u.ID})
		finish(w, 201, p, e)
		return
	}
	if readMethod(r) {
		p, e := h.project(r, u, id, auth.Viewer)
		finish(w, 200, p, e)
		return
	}
	if r.Method == "DELETE" {
		q, ok := getQuery(w, r, "hard")
		if !ok {
			return
		}
		if q.yes("hard") {
			if _, e := h.project(r, u, id, auth.Admin); e != nil {
				problem(w, e)
				return
			}
			e := svc.Store().DeleteProject(ctx, id)
			finish(w, 204, nil, e)
			return
		}
		g, e := svc.LockWorkingCopy(ctx, "project:"+id)
		if e != nil {
			problem(w, e)
			return
		}
		defer g.Release()
		p, e := h.project(r, u, id, auth.Editor)
		if e == nil {
			p.Archived = true
			_, e = svc.Store().WriteProject(ctx, p)
		}
		finish(w, 204, nil, e)
		return
	}
	b, ok := decode(w, r, updateProjectSchema, httpjson.DefaultBodyLimit)
	if !ok {
		return
	}
	g, e := svc.LockWorkingCopy(ctx, "project:"+id)
	if e != nil {
		problem(w, e)
		return
	}
	defer g.Release()
	p, e := h.project(r, u, id, auth.Editor)
	if e != nil {
		problem(w, e)
		return
	}
	if n := str(b, "name"); n != nil {
		p.Name, e = designhall.CleanTitle(*n)
		if e != nil {
			problem(w, e)
			return
		}
	}
	if d := str(b, "description"); d != nil {
		p.Description = take(*d, 4000)
	}
	p.EpicStoryID = patchOpt(p.EpicStoryID, str(b, "epic_story_id"))
	if e = h.story(r, p.EpicStoryID); e != nil {
		problem(w, e)
		return
	}
	p.SwarmProjectID = patchOpt(p.SwarmProjectID, str(b, "swarm_project_id"))
	p.BrandKitID = patchOpt(p.BrandKitID, str(b, "brand_kit_id"))
	p.CoverArtifactID = patchOpt(p.CoverArtifactID, str(b, "cover_artifact_id"))
	for _, id := range []*string{p.BrandKitID, p.CoverArtifactID} {
		if id != nil {
			ar, e := svc.Store().RequireArtifact(ctx, *id)
			if e != nil {
				problem(w, e)
				return
			}
			if ar.WorkspaceID != p.WorkspaceID {
				problem(w, invalid("artifact "+*id+" belongs to another workspace"))
				return
			}
		}
	}
	if archived := httpjson.BoolField(b, "archived"); archived != nil {
		p.Archived = *archived
	}
	if m := raw(b, "meta"); m != nil {
		p.Meta, e = designhall.MergeMeta(p.Meta, m)
		if e == nil {
			p.Meta, e = designhall.BoundJSON(p.Meta, 32768, "meta")
		}
		if e != nil {
			problem(w, e)
			return
		}
	}
	out, e := svc.Store().WriteProject(ctx, p)
	finish(w, 200, out, e)
}
