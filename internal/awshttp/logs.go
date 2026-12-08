package awshttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/httpjson"
)

var insightsSchema = httpjson.Schema{Name: "InsightsReq", Fields: []httpjson.Field{{Name: "groups", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.String}}, stringField("query", true), {Name: "start", Kind: httpjson.Int64, Required: true}, {Name: "end", Kind: httpjson.Int64, Required: true}, unsignedField("limit", 32)}}

func (h *Handler) logGroups(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "prefix", "token", "max", "region")
	if !ok {
		return
	}
	max, ok := q.u32(w, "max")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "metrics", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.LogGroups(r.Context(), row, aws.LogGroupsQuery{Prefix: q.str("prefix"), Token: q.str("token"), Max: max, Region: q.str("region")})
	reply(w, r, v, e)
}
func (h *Handler) logStreams(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "group", "prefix", "token", "max", "region")
	if !ok {
		return
	}
	group, ok := q.required(w, "group")
	if !ok {
		return
	}
	max, ok := q.u32(w, "max")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "metrics", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.LogStreams(r.Context(), row, aws.LogStreamsQuery{Group: group, Prefix: q.str("prefix"), Token: q.str("token"), Max: max, Region: q.str("region")})
	reply(w, r, v, e)
}
func (h *Handler) logEvents(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "group", "streams", "pattern", "start", "end", "token", "max", "region")
	if !ok {
		return
	}
	group, ok := q.required(w, "group")
	if !ok {
		return
	}
	start, ok := q.i64(w, "start")
	if !ok {
		return
	}
	end, ok := q.i64(w, "end")
	if !ok {
		return
	}
	max, ok := q.u32(w, "max")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "metrics", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.FilterLogEvents(r.Context(), row, aws.LogEventsQuery{Group: group, Streams: q.str("streams"), Pattern: q.str("pattern"), Start: start, End: end, Token: q.str("token"), Max: max, Region: q.str("region")})
	reply(w, r, v, e)
}
func (h *Handler) startInsights(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	req, ok := decode[aws.InsightsRequest](w, r, insightsSchema, false)
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "metrics", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.StartInsights(r.Context(), row, req, q.str("region"))
	reply(w, r, v, e)
}
func (h *Handler) insightsResults(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "metrics", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.InsightsResults(r.Context(), row, p["qid"], q.str("region"))
	reply(w, r, v, e)
}
func (h *Handler) stopInsights(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "metrics", nil)
	if !ok {
		return
	}
	if e := h.o.Service.StopInsights(r.Context(), row, p["qid"], q.str("region")); e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(204)
}
