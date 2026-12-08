//go:build !otto_k8s_monitor_plugin_only

package k8shttp

import (
	"net/http"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/k8s/monitor"
	"strconv"
	"strings"
)

type FleetOptions struct {
	Options
	Fleet *monitor.FleetService
}
type fleetHandler struct {
	handler
	fleet *monitor.FleetService
}

func NewFleet(o FleetOptions) (http.Handler, error) {
	if e := validOptions(o.Options); e != nil {
		return nil, e
	}
	if o.Fleet == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes fleet HTTP requires actual fleet service"}
	}
	return &fleetHandler{handler{o.Options}, o.Fleet}, nil
}
func (h *fleetHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headResponse{w}
	}
	a, key, ok := admitFleet(h.handler, w, r)
	if !ok {
		return
	}
	q, ok := fleetQuery(w, r)
	if !ok {
		return
	}
	var v monitor.HealthDigest
	var e error
	switch key {
	case "filters":
		v, e = h.fleet.Filters(r.Context(), a.EffectiveUser, q)
	case "table":
		v, e = h.fleet.Table(r.Context(), a.EffectiveUser, q)
	case "series":
		v, e = h.fleet.Series(r.Context(), a.EffectiveUser, q)
	case "series/batch":
		v, e = h.fleet.SeriesBatch(r.Context(), a.EffectiveUser, q)
	case "events":
		v, e = h.fleet.Events(r.Context(), a.EffectiveUser, q)
	case "requests":
		v, e = h.fleet.Requests(r.Context(), a.EffectiveUser, q)
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, v)
}
func fleetQuery(w http.ResponseWriter, r *http.Request) (monitor.FleetQuery, bool) {
	q := monitor.FleetQuery{}
	texts := map[string]**string{"window": &q.Window, "cluster": &q.Cluster, "ns": &q.NS, "workload": &q.Workload, "pod": &q.Pod, "group": &q.Group, "sort": &q.Sort, "dir": &q.Dir, "metric": &q.Metric, "metrics": &q.Metrics, "by": &q.By, "class": &q.Class}
	nums := map[string]**uint32{"limit": &q.Limit, "offset": &q.Offset, "step": &q.Step}
	seen := map[string]bool{}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		key, v, _ := strings.Cut(pair, "=")
		key = formComponent(key)
		text, ist := texts[key]
		num, isn := nums[key]
		if !ist && !isn {
			continue
		}
		if seen[key] {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+key+"`")
			return q, false
		}
		seen[key] = true
		v = formComponent(v)
		if ist {
			*text = &v
			continue
		}
		n, e := strconv.ParseUint(strings.TrimPrefix(v, "+"), 10, 32)
		if e != nil {
			why := "invalid digit found in string"
			if v == "" {
				why = "cannot parse integer from empty string"
			} else if ne, ok := e.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
				why = "number too large to fit in target type"
			}
			httpjson.Text(w, 400, "Failed to deserialize query string: "+key+": "+why)
			return q, false
		}
		u := uint32(n)
		*num = &u
	}
	return q, true
}
