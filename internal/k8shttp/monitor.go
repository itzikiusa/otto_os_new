//go:build !otto_k8s_monitor_plugin_only

package k8shttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/k8s/monitor"
)

type MonitorOptions struct {
	Options
	Dashboard *monitor.DashboardService
}
type monitorHandler struct {
	handler
	service *monitor.DashboardService
}

func NewMonitor(o MonitorOptions) (http.Handler, error) {
	if e := validOptions(o.Options); e != nil {
		return nil, e
	}
	if o.Dashboard == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes monitoring HTTP requires actual dashboard service"}
	}
	return &monitorHandler{handler{o.Options}, o.Dashboard}, nil
}
func (h *monitorHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headResponse{w}
	}
	a, id, key, ok := admitMonitor(h.handler, w, r)
	if !ok {
		return
	}
	ctx, user := r.Context(), a.EffectiveUser
	switch key {
	case "config":
		if r.Method == "PUT" {
			var cfg monitor.Config
			if !decode(w, r, monitor.ConfigSchema(), &cfg) {
				return
			}
			v, e := h.service.PutConfig(ctx, user, id, cfg)
			response(w, r, 200, v, e)
		} else {
			v, e := h.service.GetConfig(ctx, user, id)
			response(w, r, 200, v, e)
		}
	case "test":
		schema := httpjson.Schema{Name: "TestReq", Fields: []httpjson.Field{textField("ns", false), textField("pod", false)}}
		m, ok := httpjson.OptionalDecode(w, r, schema)
		if !ok {
			return
		}
		raw, e := json.Marshal(m)
		if e != nil {
			problem(w, r, e)
			return
		}
		var req monitor.TestRequest
		if m != nil {
			if e = json.Unmarshal(raw, &req); e != nil {
				problem(w, r, e)
				return
			}
		}
		v, e := h.service.TestProbes(ctx, user, id, req)
		response(w, r, 200, v, e)
	case "run":
		v, e := h.service.RunNow(ctx, user, id)
		response(w, r, 200, v, e)
	case "overview", "workloads", "health":
		q, ok := stringQuery(w, r, []string{"window", "ns"}, nil)
		if !ok {
			return
		}
		query := monitor.WindowQuery{Window: q["window"], NS: q["ns"]}
		if key == "overview" {
			v, e := h.service.Overview(ctx, user, query)
			response(w, r, 200, v, e)
		} else if key == "workloads" {
			v, e := h.service.Workloads(ctx, user, id, query)
			response(w, r, 200, v, e)
		} else {
			v, e := h.service.Health(ctx, user, id, query)
			response(w, r, 200, v, e)
		}
	case "series":
		q, nums, ok := monitorQuery(w, r, []string{"metric", "workload", "pod", "window", "ns"}, []string{"step"}, []string{"metric"})
		if !ok {
			return
		}
		v, e := h.service.Series(ctx, user, id, monitor.DashboardSeriesQuery{Metric: *q["metric"], Workload: q["workload"], Pod: q["pod"], Window: q["window"], NS: q["ns"], Step: nums["step"]})
		response(w, r, 200, v, e)
	case "events":
		q, ok := readMonitorEventsQuery(w, r)
		if !ok {
			return
		}
		v, e := h.service.Events(ctx, user, id, q)
		response(w, r, 200, v, e)
	}
}
