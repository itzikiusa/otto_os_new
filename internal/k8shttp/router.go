package k8shttp

import (
	"net/http"
	"otto/internal/core"
	"otto/internal/k8s"
)

// CompositionOptions borrows profile-owned services/caches. New does not start
// collectors or installers and does not close borrowed process owners. The host
// must drain requests, close gateways/pod runtime/cluster service, then its DB.
type CompositionOptions struct {
	RegistryOptions
	Lists          *k8s.ListCache
	Gateways       *k8s.ListGateways
	DashboardCache ReadFlights
	Monitor        http.Handler
	Fleet          http.Handler
	PodHTTP        *k8s.PodHTTPService
	LogRunner      k8s.LogRunner
}
type router struct{ registry, reads, actions, pod, logs, monitor, fleet http.Handler }

func New(o CompositionOptions) (http.Handler, error) {
	registry, e := NewRegistry(o.RegistryOptions)
	if e != nil {
		return nil, e
	}
	reads, e := NewReads(ReadsOptions{RegistryOptions: o.RegistryOptions, Lists: o.Lists, Gateways: o.Gateways, Dashboard: o.DashboardCache})
	if e != nil {
		return nil, e
	}
	actions, e := NewActions(ActionsOptions{RegistryOptions: o.RegistryOptions, Lists: o.Lists})
	if e != nil {
		return nil, e
	}
	pod, e := NewPodActions(PodActionsOptions{ActionsOptions: ActionsOptions{RegistryOptions: o.RegistryOptions, Lists: o.Lists}, PodHTTP: o.PodHTTP})
	if e != nil {
		return nil, e
	}
	logs, e := NewLogs(LogsOptions{RegistryOptions: o.RegistryOptions, Runner: o.LogRunner})
	if e != nil {
		return nil, e
	}
	if o.Monitor == nil || o.Fleet == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes HTTP requires monitoring route handlers"}
	}
	return &router{registry, reads, actions, pod, logs, o.Monitor, o.Fleet}, nil
}
func Handles(path string) bool {
	if matchRegistry(path).pattern != "" {
		return true
	}
	if key, _, _, _ := matchRead(path); key != "" {
		return true
	}
	if _, key := matchAction(path); key != "" {
		return true
	}
	if _, key, _, _ := matchPod(path); key != "" {
		return true
	}
	if id, _, _, _ := matchLogs(path); id != "" {
		return true
	}
	if _, key, _ := matchMonitor(path); key != "" {
		return true
	}
	return fleetPath(path)
}
func fleetPath(path string) bool {
	switch path {
	case "/api/v1/k8s/monitor/fleet/filters", "/api/v1/k8s/monitor/fleet/table", "/api/v1/k8s/monitor/fleet/series", "/api/v1/k8s/monitor/fleet/series/batch", "/api/v1/k8s/monitor/fleet/events", "/api/v1/k8s/monitor/fleet/requests":
		return true
	}
	return false
}
func (h *router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.EscapedPath()
	switch {
	case matchRegistry(p).pattern != "":
		h.registry.ServeHTTP(w, r)
	case readPath(p):
		h.reads.ServeHTTP(w, r)
	case actionPath(p):
		h.actions.ServeHTTP(w, r)
	case podPath(p):
		h.pod.ServeHTTP(w, r)
	case logsPath(p):
		h.logs.ServeHTTP(w, r)
	case monitorPath(p):
		h.monitor.ServeHTTP(w, r)
	case fleetPath(p):
		h.fleet.ServeHTTP(w, r)
	default:
		if r.Method == "HEAD" {
			w = headResponse{w}
		}
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + p})
	}
}
func readPath(p string) bool    { k, _, _, _ := matchRead(p); return k != "" }
func actionPath(p string) bool  { _, k := matchAction(p); return k != "" }
func podPath(p string) bool     { _, k, _, _ := matchPod(p); return k != "" }
func logsPath(p string) bool    { id, _, _, _ := matchLogs(p); return id != "" }
func monitorPath(p string) bool { _, k, _ := matchMonitor(p); return k != "" }

type Route struct {
	Pattern string
	Methods []string
}

// Routes reports the static mounted surface, counting Axum's implicit HEAD
// handlers separately. It does not claim any daemon has mounted this adapter.
func Routes() []Route {
	return []Route{
		{"/api/v1/k8s/status", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/install", []string{"POST"}},
		{"/api/v1/k8s/discover", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters", []string{"GET", "HEAD", "POST"}},
		{"/api/v1/k8s/clusters/import", []string{"POST"}},
		{"/api/v1/k8s/clusters/{id}", []string{"GET", "HEAD", "PATCH", "DELETE"}},
		{"/api/v1/k8s/clusters/{id}/test", []string{"POST"}},
		{"/api/v1/k8s/clusters/{id}/capabilities", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters/{id}/namespaces", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters/{id}/nodes", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters/{id}/resources", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters/{id}/resource", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters/{id}/pods/{ns}/{name}/containers", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters/{id}/pods/{ns}/{name}/logs", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters/{id}/logs", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters/{id}/metrics", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters/{id}/exec", []string{"POST"}},
		{"/api/v1/k8s/clusters/{id}/k9s", []string{"POST"}},
		{"/api/v1/k8s/clusters/{id}/actions", []string{"POST"}},
		{"/api/v1/k8s/clusters/{id}/pod-http", []string{"POST"}},
		{"/api/v1/k8s/clusters/{id}/pod-actions", []string{"GET", "HEAD", "PUT"}},
		{"/api/v1/k8s/clusters/{id}/pod-actions/{action_id}", []string{"DELETE"}},
		{"/api/v1/k8s/monitor/overview", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters/{id}/monitor", []string{"GET", "HEAD", "PUT"}},
		{"/api/v1/k8s/clusters/{id}/monitor/test", []string{"POST"}},
		{"/api/v1/k8s/clusters/{id}/monitor/run", []string{"POST"}},
		{"/api/v1/k8s/clusters/{id}/monitor/workloads", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters/{id}/monitor/series", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters/{id}/monitor/events", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/clusters/{id}/monitor/health", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/monitor/fleet/filters", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/monitor/fleet/table", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/monitor/fleet/series", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/monitor/fleet/series/batch", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/monitor/fleet/events", []string{"GET", "HEAD"}},
		{"/api/v1/k8s/monitor/fleet/requests", []string{"GET", "HEAD"}},
	}
}
