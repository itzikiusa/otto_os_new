package producthttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
)

func learningSchema(create bool) httpjson.Schema {
	fields := []httpjson.Field{}
	for _, key := range []string{"kind", "title", "body"} {
		fields = append(fields, httpjson.Field{Name: key, Kind: httpjson.String, Required: create, Nullable: !create, Default: !create})
	}
	fields = append(fields, httpjson.Field{Name: "tags", Kind: httpjson.String, Nullable: true, Default: true}, httpjson.Field{Name: "refs", Kind: httpjson.Value, Nullable: true, Default: true})
	name := "UpdateLearningReq"
	if create {
		name = "NewLearningReq"
		fields = append(fields, httpjson.Field{Name: "source_story_id", Kind: httpjson.String, Nullable: true, Default: true})
	} else {
		fields = append(fields, httpjson.Field{Name: "active", Kind: httpjson.Bool, Nullable: true, Default: true})
	}
	return httpjson.Schema{Name: name, Fields: fields}
}
func (h *Handler) learning(w http.ResponseWriter, r *http.Request, a auth.Context, name string, p map[string]string) {
	ctx := r.Context()
	var result any
	var err error
	if name == "learnings" && (r.Method == "GET" || r.Method == "HEAD") {
		q, ok := readQuery(w, r, name)
		if !ok {
			return
		}
		err = h.roles.Check(ctx, a.EffectiveUser, p["ws"], auth.Viewer)
		if err == nil {
			result, err = h.o.Repository.ListLearnings(ctx, q.active)
		}
	} else {
		create := name == "learnings"
		var patch productrepo.LearningPatch
		var refs *string
		var newRow productrepo.NewLearning
		if create || r.Method == "PATCH" {
			fields, ok := httpjson.Decode(w, r, learningSchema(create))
			if !ok {
				return
			}
			raw, exists := fields["refs"]
			if exists && string(raw) != "null" {
				// Materialize source Value once, preserving insertion order and number kind.
				value, e := orderedjson.Decode(raw)
				if e != nil {
					problem(w, r, e)
					return
				}
				encoded, e := orderedjson.Marshal(value)
				if e != nil {
					problem(w, r, e)
					return
				}
				text := string(encoded)
				refs = &text
			}
			patch = productrepo.LearningPatch{Kind: httpjson.StringField(fields, "kind"), Title: httpjson.StringField(fields, "title"), Body: httpjson.StringField(fields, "body"), Tags: httpjson.StringField(fields, "tags"), RefsJSON: refs, Active: httpjson.BoolField(fields, "active")}
			if create {
				newRow = productrepo.NewLearning{WorkspaceID: p["ws"], Kind: *patch.Kind, Title: *patch.Title, Body: *patch.Body, RefsJSON: "[]", CreatedBy: a.EffectiveUser.ID, SourceStoryID: httpjson.StringField(fields, "source_story_id")}
				if patch.Tags != nil {
					newRow.Tags = *patch.Tags
				}
				if refs != nil {
					newRow.RefsJSON = *refs
				}
			}
		}
		ws := p["ws"]
		if !create {
			var row productrepo.ProductLearning
			row, err = h.o.Repository.GetLearning(ctx, p["lid"])
			ws = row.WorkspaceID
		}
		if err == nil {
			err = h.roles.Check(ctx, a.EffectiveUser, ws, auth.Editor)
		}
		if err == nil {
			switch {
			case create:
				result, err = h.o.Repository.CreateLearning(ctx, newRow)
			case r.Method == "DELETE":
				err = h.o.Repository.DeleteLearning(ctx, p["lid"])
			case name == "accept-learning":
				active := true
				result, err = h.o.Repository.UpdateLearning(ctx, p["lid"], productrepo.LearningPatch{Active: &active})
			default:
				result, err = h.o.Repository.UpdateLearning(ctx, p["lid"], patch)
			}
		}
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
