//go:build !otto_k8s_monitor_plugin_only

package k8shttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/k8s"
	"otto/internal/k8s/monitor"
	"strings"
	"testing"
)

func TestMonitorHTTPActualStoreOfflineShapesExtractionAndRouteMethods(t *testing.T) {
	f := registry(t, fixtureExecutor(func(context.Context, k8s.Invocation) (k8s.CLIOutput, error) {
		t.Fatal("offline dashboard must not invoke CLI")
		return k8s.CLIOutput{}, nil
	}))
	w := f.req("POST", "clusters", `{"name":"monitor","context_name":"ctx","default_namespace":"shop"}`)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var c k8s.Cluster
	_ = json.Unmarshal(w.Body.Bytes(), &c)
	service, e := monitor.NewDashboardService(monitor.DashboardOptions{Store: f.store, Factory: f.srv, Cache: monitor.NewDashboardCache(), Latest: monitor.NewLatestSnapshots()})
	if e != nil {
		t.Fatal(e)
	}
	h, e := NewMonitor(MonitorOptions{Options: Options{Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Policy: NewPolicy(f.store, func(*http.Request, auth.Context, string) error { return f.guardErr })}, Dashboard: service})
	if e != nil {
		t.Fatal(e)
	}
	f.h = h
	base := "clusters/" + c.ID + "/monitor"
	cfg := monitor.DefaultConfig()
	raw, e := json.Marshal(cfg)
	if e != nil {
		t.Fatal(e)
	}
	w = f.req("PUT", base, string(raw))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"presets":[{"id":`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		method, path, body string
		code               int
		text               string
	}{{"GET", base, "", 200, `"status":null`}, {"HEAD", base, "", 200, ""}, {"PUT", base, `{}`, 422, "missing field `enabled`"}, {"POST", base + "/test", "", 400, "no probes configured"}, {"POST", base + "/test", `{"ns":null,"pod":23}`, 422, "expected a string"}, {"POST", base + "/run", "", 409, "usage engine (ClickHouse) is not available"}, {"GET", base + "/workloads", "", 409, "usage engine (ClickHouse) is not available"}, {"GET", base + "/series?metric=cpu", "", 409, "usage engine (ClickHouse) is not available"}, {"GET", base + "/series", "", 400, "missing field `metric`"}, {"GET", base + "/series?metric=cpu&step=-1", "", 400, "invalid digit found in string"}, {"GET", base + "/events?limit=1&limit=2", "", 400, "duplicate field `limit`"}, {"GET", base + "/events", "", 409, "usage engine (ClickHouse) is not available"}, {"GET", base + "/health", "", 200, `"collector":{"enabled":false,"error":"usage engine (ClickHouse) is not available","ok":false}`}, {"GET", "monitor/overview", "", 200, `"health":"off"`}, {"POST", base + "/health", "", 405, ""}, {"GET", base + "/run", "", 405, ""}, {"GET", base + "/unknown", "", 404, "not_found"}, {"HEAD", base + "/series?metric=cpu&step=bad", "", 400, ""}} {
		w = f.req(tc.method, tc.path, tc.body)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.text) || tc.method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	// The HTTP schema is the shared typed visitor, not generic Value
	// prevalidation: ignored unknown fields retain Serde IgnoredAny semantics.
	body := strings.TrimSuffix(string(raw), "}") + `,"unused":"\ud800"}`
	w = f.req("PUT", base, body)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	_ = monitor.ConfigSchema()
}
