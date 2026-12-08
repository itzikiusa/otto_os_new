package producthttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/productrepo"
)

func discussionSchema(name string) httpjson.Schema {
	optional := func(n string) httpjson.Field {
		return httpjson.Field{Name: n, Kind: httpjson.String, Nullable: true, Default: true}
	}
	required := func(n string) httpjson.Field { return httpjson.Field{Name: n, Kind: httpjson.String, Required: true} }
	switch name {
	case "create-question":
		return httpjson.Schema{Name: "NewQuestionReq", Fields: []httpjson.Field{required("text"), optional("rationale"), optional("category")}}
	case "update-question":
		return httpjson.Schema{Name: "UpdateQuestionReq", Fields: []httpjson.Field{optional("text"), optional("rationale"), optional("category"), optional("status"), optional("answer")}}
	case "create-note":
		return httpjson.Schema{Name: "NewNoteReq", Fields: []httpjson.Field{required("body"), optional("section")}}
	default:
		return httpjson.Schema{Name: "UpdateNoteReq", Fields: []httpjson.Field{required("body")}}
	}
}
func (h *Handler) discussion(w http.ResponseWriter, r *http.Request, a auth.Context, name string, p map[string]string) {
	var fields map[string]json.RawMessage
	// Keep the source Json extractor ahead of row lookup/workspace authorization.
	if r.Method != "DELETE" {
		decoded, ok := httpjson.Decode(w, r, discussionSchema(name))
		if !ok {
			return
		}
		fields = decoded
	}
	sid := p["sid"]
	var err error
	if p["qid"] != "" {
		var q productrepo.ProductQuestion
		q, err = h.o.Repository.GetQuestion(r.Context(), p["qid"])
		sid = q.StoryID
	}
	if p["nid"] != "" {
		var n productrepo.ProductNote
		n, err = h.o.Repository.GetNote(r.Context(), p["nid"])
		sid = n.StoryID
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	story, err := h.o.Repository.GetStory(r.Context(), sid)
	if err == nil {
		err = h.roles.Check(r.Context(), a.EffectiveUser, story.WorkspaceID, auth.Editor)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	str := func(key string) *string { return httpjson.StringField(fields, key) }
	val := func(key, def string) string {
		if v := str(key); v != nil {
			return *v
		}
		return def
	}
	var result any
	var event *productrepo.NewEvent
	switch name {
	case "create-question":
		text := val("text", "")
		result, err = h.o.Repository.CreateQuestion(r.Context(), productrepo.NewQuestion{StoryID: sid, Text: text, Rationale: val("rationale", ""), Category: val("category", "general"), CreatedBy: a.EffectiveUser.ID})
		event = &productrepo.NewEvent{StoryID: sid, Section: "questions", Kind: "create", Summary: "Question added: " + text, ActorID: &a.EffectiveUser.ID}
	case "update-question":
		patch := productrepo.QuestionPatch{Text: str("text"), Rationale: str("rationale"), Category: str("category"), Status: str("status")}
		if answer := str("answer"); answer != nil {
			patch.Answer = &answer
		}
		result, err = h.o.Repository.UpdateQuestion(r.Context(), p["qid"], patch)
	case "delete-question":
		err = h.o.Repository.DeleteQuestion(r.Context(), p["qid"])
	case "create-note":
		result, err = h.o.Repository.CreateNote(r.Context(), productrepo.NewNote{StoryID: sid, Section: str("section"), Body: val("body", ""), AuthorID: a.EffectiveUser.ID})
		event = &productrepo.NewEvent{StoryID: sid, Section: val("section", "notes"), Kind: "create", Summary: "Note added", ActorID: &a.EffectiveUser.ID}
	case "update-note":
		result, err = h.o.Repository.UpdateNote(r.Context(), p["nid"], val("body", ""))
	case "delete-note":
		err = h.o.Repository.DeleteNote(r.Context(), p["nid"])
	}
	// Source performs separate writes: event failure is returned after creation.
	if err == nil && event != nil {
		_, err = h.o.Repository.AddEvent(r.Context(), *event)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	if r.Method == "DELETE" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	write(w, r, http.StatusOK, result)
}
