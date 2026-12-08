//go:build !otto_k8s_monitor_plugin_only

package k8shttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/k8s"
	"otto/internal/k8s/monitor"
	"strings"
	"testing"
)

func TestComposedSourceRouterAll36Templates67MethodsAndNoAliases(t *testing.T) {
	f := registry(t)
	cache := monitor.NewDashboardCache()
	latest := monitor.NewLatestSnapshots()
	dashboard, e := monitor.NewDashboardService(monitor.DashboardOptions{Store: f.store, Factory: f.srv, Cache: cache, Latest: latest})
	if e != nil {
		t.Fatal(e)
	}
	fleet, e := monitor.NewFleetService(monitor.FleetOptions{Store: f.store, Cache: cache})
	if e != nil {
		t.Fatal(e)
	}
	gateways := k8s.NewListGateways(k8s.ProxyOptions{TempDir: t.TempDir(), Environment: []string{}})
	t.Cleanup(gateways.Close)
	pod := k8s.NewPodHTTP(k8s.ProxyOptions{TempDir: t.TempDir(), Environment: []string{}})
	t.Cleanup(pod.Close)
	calls := 0
	options := Options{Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Policy: NewPolicy(f.store, func(*http.Request, auth.Context, string) error { calls++; return nil })}
	monitorHandler, e := NewMonitor(MonitorOptions{Options: options, Dashboard: dashboard})
	if e != nil {
		t.Fatal(e)
	}
	fleetHandler, e := NewFleet(FleetOptions{Options: options, Fleet: fleet})
	if e != nil {
		t.Fatal(e)
	}
	h, e := New(CompositionOptions{RegistryOptions: RegistryOptions{Options: options, Store: f.store, Clusters: f.srv}, Lists: k8s.NewListCache(), Gateways: gateways, DashboardCache: cache, Monitor: monitorHandler, Fleet: fleetHandler, PodHTTP: pod, LogRunner: k8s.LogRunner{Environment: []string{}}})
	if e != nil {
		t.Fatal(e)
	}
	f.h = h
	routes := Routes()
	if len(routes) != 36 {
		t.Fatal("source templates", len(routes))
	}
	methods := 0
	for _, route := range routes {
		path := strings.ReplaceAll(route.Pattern, "/api/v1/k8s/", "")
		path = strings.NewReplacer("{id}", "missing", "{ns}", "shop", "{name}", "pod", "{action_id}", "missing").Replace(path)
		if !Handles("/api/v1/k8s/" + path) {
			t.Fatal("unmatched declared route", route)
		}
		w := f.req("TRACE", path, "")
		if w.Code != 405 || w.Header().Get("Allow") != strings.Join(route.Methods, ",") {
			t.Fatal(route, w.Code, w.Header(), w.Body.String())
		}
		for _, method := range route.Methods {
			methods++
			body := ""
			if method == "POST" || method == "PUT" || method == "PATCH" {
				body = `{}`
			}
			w = f.req(method, path, body)
			if w.Code == 405 {
				t.Fatal("declared method rejected", route, method, w.Header())
			}
			if method == "HEAD" && w.Body.Len() != 0 {
				t.Fatal("HEAD rejection body", route, w.Body.String())
			}
		}
	}
	if methods != 67 {
		t.Fatal("source method-template pairs inclHEAD", methods)
	}
	if calls != 67 {
		t.Fatal("admission count", calls)
	}
	for _, path := range []string{"kubernetes/status", "clusters/", "clusters/id/context", "clusters/id/monitor/series/batch", "monitor/fleet/table/", "clusters/id/pods/shop/pod/logs/more"} {
		if Handles("/api/v1/k8s/" + path) {
			t.Fatal("invented route", path)
		}
		w := f.req("GET", path, "")
		if w.Code != 404 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
}
