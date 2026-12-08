package awshttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/httpjson"
)

var athenaQuerySchema = httpjson.Schema{Name: "QueryReq", Fields: []httpjson.Field{stringField("sql", true), stringField("database", false), stringField("workgroup", false), stringField("output_location", false), {Name: "confirm", Kind: httpjson.Bool, Default: true}}}

func (h *Handler) athenaWorkgroups(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "athena_view", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.AthenaWorkgroups(r.Context(), row, q.str("region"))
	reply(w, r, v, e)
}
func (h *Handler) athenaWorkgroupDetail(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "athena_view", nil)
	if !ok {
		return
	}
	v, err := h.o.Service.AthenaWorkgroupDetail(r.Context(), row, p["name"], q.str("region"))
	reply(w, r, v, err)
}
func catalogQuery(w http.ResponseWriter, r *http.Request) (aws.AthenaCatalogQuery, bool) {
	q, ok := query(w, r, "catalog", "database", "region")
	return aws.AthenaCatalogQuery{Catalog: q.str("catalog"), Database: q.str("database"), Region: q.str("region")}, ok
}
func (h *Handler) athenaDatabases(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := catalogQuery(w, r)
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "athena_view", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.AthenaDatabases(r.Context(), row, q)
	reply(w, r, v, e)
}
func (h *Handler) athenaTables(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := catalogQuery(w, r)
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "athena_view", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.AthenaTables(r.Context(), row, q)
	reply(w, r, v, e)
}
func (h *Handler) athenaHistory(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "workgroup", "max", "region")
	if !ok {
		return
	}
	max, ok := q.unsigned(w, "max", 64)
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "athena_view", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.AthenaHistory(r.Context(), row, aws.AthenaHistoryQuery{Workgroup: q.str("workgroup"), Max: max, Region: q.str("region")})
	reply(w, r, v, e)
}
func (h *Handler) athenaQuery(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	req, ok := decode[aws.AthenaQueryRequest](w, r, athenaQuerySchema, false)
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "athena_query", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.StartAthena(r.Context(), row, req, q.str("region"))
	if e != nil {
		problem(w, r, e)
		return
	}
	sql := []rune(req.SQL)
	if len(sql) > 2000 {
		sql = sql[:2000]
	}
	h.audit(r, a, "aws.athena.execute", v.QueryExecutionID, map[string]any{"account_id": p["id"], "database": req.Database, "workgroup": req.Workgroup, "sql": string(sql)})
	writeJSON(w, r, 200, v)
}
func (h *Handler) athenaStatus(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "token", "max", "region")
	if !ok {
		return
	}
	max, ok := q.u32(w, "max")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "athena_view", nil)
	if !ok {
		return
	}
	v, e := h.o.Service.AthenaStatus(r.Context(), row, p["qid"], aws.AthenaStatusQuery{Token: q.str("token"), Max: max, Region: q.str("region")})
	reply(w, r, v, e)
}
func (h *Handler) athenaCancel(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "athena_query", nil)
	if !ok {
		return
	}
	if e := h.o.Service.CancelAthena(r.Context(), row, p["qid"], q.str("region")); e != nil {
		problem(w, r, e)
		return
	}
	w.WriteHeader(204)
}
