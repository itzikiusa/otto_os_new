package producthttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
)

func (h *Handler) postQuestions(w http.ResponseWriter, r *http.Request, a auth.Context, sid string) {
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "PostQuestionsReq", Fields: []httpjson.Field{{Name: "ids", Kind: httpjson.Array, Element: &httpjson.Field{Kind: httpjson.String}, Required: true}, {Name: "format", Kind: httpjson.String, Nullable: true, Default: true}}})
	if !ok {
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
	var ids []string
	if err = json.Unmarshal(fields["ids"], &ids); err != nil {
		problem(w, r, err)
		return
	}
	results, err := h.o.Service.PostQuestions(r.Context(), sid, ids, httpjson.StringField(fields, "format"), a.EffectiveUser.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	type posted struct {
		ID  string  `json:"id"`
		Ref string  `json:"ref"`
		URL *string `json:"url"`
	}
	out := struct {
		Posted []posted `json:"posted"`
	}{Posted: make([]posted, 0, len(results))}
	for _, result := range results {
		out.Posted = append(out.Posted, posted{result.ID, result.Reference.ID, result.Reference.URL})
	}
	write(w, r, 200, out)
}
