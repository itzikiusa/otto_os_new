package producthttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
)

func recordSchema(name string) httpjson.Schema {
	option := func(n string, k httpjson.Kind) httpjson.Field {
		return httpjson.Field{Name: n, Kind: k, Nullable: true, Default: true}
	}
	switch name {
	case "create-transcript":
		return httpjson.Schema{Name: "NewTranscriptReq", Fields: []httpjson.Field{option("title", httpjson.String), {Name: "body", Kind: httpjson.String, Required: true}}}
	case "update-testcase":
		return httpjson.Schema{Name: "UpdateTestcaseReq", Fields: []httpjson.Field{option("title", httpjson.String), option("category", httpjson.String), option("priority", httpjson.String), option("steps", httpjson.Value), option("status", httpjson.String), option("review_note", httpjson.String), option("order_idx", httpjson.Int64)}}
	}
	field := "ids"
	schema := "BulkApproveTestcasesReq"
	if name == "reorder-testcases" {
		field = "ordered_ids"
		schema = "ReorderTestcasesReq"
	}
	return httpjson.Schema{Name: schema, Fields: []httpjson.Field{{Name: field, Kind: httpjson.Array, Element: &httpjson.Field{Kind: httpjson.String}, Required: true}}}
}
func (h *Handler) recordMutation(w http.ResponseWriter, r *http.Request, a auth.Context, name string, p map[string]string) {
	ctx := r.Context()
	var fields map[string]json.RawMessage
	if name != "delete-transcript" {
		v, ok := httpjson.Decode(w, r, recordSchema(name))
		if !ok {
			return
		}
		fields = v
	}
	sid := p["sid"]
	var err error
	if name == "delete-transcript" {
		var tr productrepo.ProductTranscript
		tr, err = h.o.Repository.GetTranscript(ctx, p["trid"])
		sid = tr.StoryID
	}
	if name == "update-testcase" {
		var tc productrepo.ProductTestcase
		tc, err = h.o.Repository.GetTestcase(ctx, p["tid"])
		if err == nil {
			var run productrepo.ProductTestcaseRun
			run, err = h.o.Repository.GetTestcaseRun(ctx, tc.RunID)
			sid = run.StoryID
		}
	}
	if name == "bulk-approve-testcases" || name == "reorder-testcases" {
		var run productrepo.ProductTestcaseRun
		run, err = h.o.Repository.GetTestcaseRun(ctx, p["rid"])
		sid = run.StoryID
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	story, err := h.o.Repository.GetStory(ctx, sid)
	if err == nil {
		err = h.roles.Check(ctx, a.EffectiveUser, story.WorkspaceID, auth.Editor)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	str := func(key string) *string { return httpjson.StringField(fields, key) }
	var result any
	switch name {
	case "create-transcript":
		title := ""
		if v := str("title"); v != nil {
			title = *v
		}
		result, err = h.o.Repository.CreateTranscript(ctx, productrepo.NewTranscript{StoryID: sid, Title: title, Body: *str("body"), CreatedBy: a.EffectiveUser.ID})
	case "delete-transcript":
		err = h.o.Repository.DeleteTranscript(ctx, p["trid"])
	case "update-testcase":
		patch := productrepo.TestcasePatch{Title: str("title"), Category: str("category"), Priority: str("priority"), Status: str("status")}
		if note := str("review_note"); note != nil {
			patch.ReviewNote = &note
		}
		if raw, ok := fields["order_idx"]; ok && string(raw) != "null" {
			var n int64
			if err = json.Unmarshal(raw, &n); err != nil {
				problem(w, r, err)
				return
			}
			patch.OrderIdx = &n
		}
		if raw, ok := fields["steps"]; ok && string(raw) != "null" {
			var value any
			value, err = orderedjson.Decode(raw)
			if err == nil {
				var encoded []byte
				encoded, err = orderedjson.Marshal(value)
				text := string(encoded)
				patch.StepsJSON = &text
			}
			if err != nil {
				problem(w, r, err)
				return
			}
		}
		result, err = h.o.Repository.UpdateTestcase(ctx, p["tid"], patch)
	case "bulk-approve-testcases", "reorder-testcases":
		field := "ids"
		if name == "reorder-testcases" {
			field = "ordered_ids"
		}
		var ids []string
		if err = json.Unmarshal(fields[field], &ids); err != nil {
			problem(w, r, err)
			return
		}
		if name == "bulk-approve-testcases" {
			var count uint64
			count, err = h.o.Repository.BulkApproveTestcases(ctx, p["rid"], ids)
			result = struct {
				Approved uint64 `json:"approved"`
			}{count}
		} else {
			err = h.o.Repository.ReorderTestcases(ctx, p["rid"], ids)
			if err == nil {
				result, err = h.o.Repository.ListTestcases(ctx, p["rid"])
			}
		}
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	if name == "delete-transcript" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	write(w, r, 200, result)
}
