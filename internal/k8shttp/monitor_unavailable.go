//go:build otto_k8s_monitor_plugin_only

package k8shttp

import (
	"errors"
	"net/http"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/k8s"
	"otto/internal/state"
)

type unavailableMonitor struct {
	handler
	store  *state.Store
	events k8s.MonitorEventReader
}

func NewUnavailableMonitor(o Options, events k8s.MonitorEventReader) (http.Handler, error) {
	if err := validOptions(o); err != nil {
		return nil, err
	}
	if events.Store == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes monitor admission requires a store"}
	}
	return &unavailableMonitor{handler{o}, events.Store, events}, nil
}

func (h *unavailableMonitor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		w = headResponse{w}
	}
	if fleetPath(r.URL.EscapedPath()) {
		if _, _, ok := admitFleet(h.handler, w, r); !ok {
			return
		}
	} else {
		a, id, route, ok := admitMonitor(h.handler, w, r)
		if !ok {
			return
		}
		if route == "events" {
			query, ok := readMonitorEventsQuery(w, r)
			if !ok {
				return
			}
			rows, err := h.events.Read(r.Context(), a.EffectiveUser, id, query)
			if !errors.Is(err, k8s.ErrMonitorEventProjectionUnavailable) {
				response(w, r, http.StatusOK, rows, err)
				return
			}
		} else if !h.admitUnavailableCluster(w, r, a, id, route) {
			return
		}
	}
	write(w, r, http.StatusNotImplemented, core.Problem{
		Code: "feature_disabled", Message: "Built-in Kubernetes monitoring is disabled in this edition",
	})
}

func (h *unavailableMonitor) admitUnavailableCluster(w http.ResponseWriter, r *http.Request, a auth.Context, id, route string) bool {
	ctx, user := r.Context(), a.EffectiveUser
	var err error
	switch route {
	case "config":
		if r.Method == http.MethodPut {
			err = k8s.RequireConfigure(ctx, h.store, user, id)
		} else {
			err = k8s.NewAccess(h.store).Check(ctx, user, id, "discover", nil)
		}
	case "test", "run":
		err = k8s.RequireConfigure(ctx, h.store, user, id)
	case "health":
		var scope k8s.NSScope
		scope, err = k8s.RequireMetrics(ctx, h.store, user, id, nil)
		if err == nil && scope.Kind != k8s.NSAll {
			err = forbidden("the health digest needs metrics on the whole cluster")
		}
	case "workloads", "series":
		ns, valid := monitorMetricsNamespace(w, r, route)
		if !valid {
			return false
		}
		_, err = k8s.RequireMetrics(ctx, h.store, user, id, ns)
	}
	if err != nil {
		problem(w, r, err)
		return false
	}
	return true
}

func monitorMetricsNamespace(w http.ResponseWriter, r *http.Request, route string) (*string, bool) {
	switch route {
	case "series":
		q, _, ok := monitorQuery(w, r, []string{"metric", "workload", "pod", "window", "ns"}, []string{"step"}, []string{"metric"})
		return q["ns"], ok
	default:
		q, ok := stringQuery(w, r, []string{"window", "ns"}, nil)
		return q["ns"], ok
	}
}
