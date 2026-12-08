package producthttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/productrepo"
)

func (h *Handler) finalPublication(w http.ResponseWriter, r *http.Request, a auth.Context, tests bool, p map[string]string) {
	var space, parent *string
	if tests {
		fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "PublishTestsReq", Fields: []httpjson.Field{{Name: "space_key", Kind: httpjson.String, Nullable: true, Default: true}, {Name: "parent_id", Kind: httpjson.String, Nullable: true, Default: true}}})
		if !ok {
			return
		}
		space, parent = httpjson.StringField(fields, "space_key"), httpjson.StringField(fields, "parent_id")
	}
	sid := ""
	var err error
	if tests {
		var run productrepo.ProductTestcaseRun
		run, err = h.o.Repository.GetTestcaseRun(r.Context(), p["rid"])
		sid = run.StoryID
	} else {
		var version productrepo.ProductStoryVersion
		version, err = h.o.Repository.GetVersion(r.Context(), p["vid"])
		sid = version.StoryID
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	story, err := h.o.Repository.GetStory(r.Context(), sid)
	if err == nil {
		err = h.roles.Check(r.Context(), a.EffectiveUser, story.WorkspaceID, auth.Editor)
	}
	if err == nil {
		err = h.o.Service.AuthorizeStoryAccount(r.Context(), sid, a.EffectiveUser)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	if tests {
		url, e := h.o.Service.PublishTestcases(r.Context(), p["rid"], a.EffectiveUser.ID, space, parent)
		if e != nil {
			problem(w, r, e)
			return
		}
		write(w, r, 200, struct {
			URL string `json:"url"`
		}{url})
		return
	}
	url, ref, err := h.o.Service.PublishVersion(r.Context(), p["vid"], a.EffectiveUser.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	write(w, r, 200, struct {
		URL string `json:"url"`
		Ref string `json:"ref"`
	}{url, ref})
}
