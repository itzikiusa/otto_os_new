package awshttp

import (
	"fmt"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/aws/metrics"
)

func (h *Handler) metrics(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "namespace", "dim_name", "dim_value", "range", "region", "instance_type")
	if !ok {
		return
	}
	namespace, ok := q.required(w, "namespace")
	if !ok {
		return
	}
	dim, ok := q.required(w, "dim_value")
	if !ok {
		return
	}
	request := metrics.Query{Namespace: namespace, DimName: q.str("dim_name"), DimValue: dim, Range: q.str("range"), Region: q.str("region"), InstanceType: q.str("instance_type")}
	row, ok := h.account(w, r, a, p["id"], "metrics", nil)
	if !ok {
		return
	}
	ns, _, e := metrics.Resolve(request)
	if e != nil {
		problem(w, r, e)
		return
	}
	feature := ns.Feature()
	if e := access.NewGrantsRepo(h.o.Store).CheckGlobal(r.Context(), a.EffectiveUser, feature, access.View, fmt.Sprintf("%s metrics require %s:View", ns.String(), feature)); e != nil {
		problem(w, r, e)
		return
	}
	v, e := h.o.Service.GetMetrics(r.Context(), row, request)
	reply(w, r, v, e)
}
