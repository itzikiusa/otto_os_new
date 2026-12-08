package producthttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
)

func (h *Handler) draft(w http.ResponseWriter, r *http.Request, actor auth.Context, name string, p map[string]string) {
	schema := httpjson.Schema{Name: "NewDraftReq", Fields: []httpjson.Field{{Name: "title", Kind: httpjson.String, Nullable: true, Default: true}}}
	if name == "update-draft" {
		schema = httpjson.Schema{Name: "UpdateDraftReq", Fields: []httpjson.Field{{Name: "title", Kind: httpjson.String, Required: true}, {Name: "body_md", Kind: httpjson.String, Required: true}}}
	}
	fields, ok := httpjson.Decode(w, r, schema)
	if !ok {
		return
	}
	ws := p["ws"]
	if name == "update-draft" {
		story, e := h.o.Repository.GetStory(r.Context(), p["sid"])
		if e != nil {
			problem(w, r, e)
			return
		}
		ws = story.WorkspaceID
	}
	if e := h.roles.Check(r.Context(), actor.EffectiveUser, ws, auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	if name == "create-draft" {
		detail, e := h.o.Service.CreateDraft(r.Context(), ws, actor.EffectiveUser.ID, httpjson.StringField(fields, "title"))
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, detail)
		return
	}
	detail, e := h.o.Service.UpdateDraftBody(r.Context(), p["sid"], *httpjson.StringField(fields, "title"), *httpjson.StringField(fields, "body_md"), actor.EffectiveUser.ID)
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, detail)
}
