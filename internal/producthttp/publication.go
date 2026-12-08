package producthttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/product"
)

func (h *Handler) publish(w http.ResponseWriter, r *http.Request, actor auth.Context, name string, p map[string]string) {
	schema := product.PublishAsStoryRequestSchema()
	if name == "publish-rfc" {
		schema = product.PublishAsRFCRequestSchema()
	}
	fields, ok := httpjson.Decode(w, r, schema)
	if !ok {
		return
	}
	// Reuse the actual typed request parser for positional ReviewedContent rather
	// than decoding nested sequences with encoding/json's object-only structs.
	raw, e := json.Marshal(fields)
	if e != nil {
		problem(w, r, e)
		return
	}
	var storyReq product.PublishAsStoryRequest
	var rfcReq product.PublishAsRFCRequest
	if name == "publish-story" {
		e = json.Unmarshal(raw, &storyReq)
	} else {
		e = json.Unmarshal(raw, &rfcReq)
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	story, e := h.o.Repository.GetStory(r.Context(), p["sid"])
	if e != nil {
		problem(w, r, e)
		return
	}
	if e = h.roles.Check(r.Context(), actor.EffectiveUser, story.WorkspaceID, auth.Editor); e != nil {
		problem(w, r, e)
		return
	}
	account := storyReq.AccountID
	if name == "publish-rfc" {
		account = rfcReq.AccountID
	}
	if e = h.o.Service.AuthorizeAccountID(r.Context(), account, actor.EffectiveUser); e != nil {
		problem(w, r, e)
		return
	}
	var detail product.ProductStoryDetail
	if name == "publish-story" {
		detail, e = h.o.Service.PublishAsStory(r.Context(), story.ID, storyReq, actor.EffectiveUser.ID)
	} else {
		detail, e = h.o.Service.PublishAsRFC(r.Context(), story.ID, rfcReq, actor.EffectiveUser.ID)
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, detail)
}
