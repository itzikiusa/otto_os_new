//go:build !otto_k8s_monitor_plugin_only

package k8shttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/k8s/monitor"
	"strings"
	"sync"
	"testing"
)

type fleetSink struct {
	mu      sync.Mutex
	queries []string
}

func (*fleetSink) Available() bool                                    { return true }
func (*fleetSink) Exec(context.Context, string) error                 { panic("fleet writes") }
func (*fleetSink) InsertNDJSON(context.Context, string, string) error { panic("fleet writes") }
func (p *fleetSink) QueryRows(_ context.Context, q string) ([]any, error) {
	p.mu.Lock()
	p.queries = append(p.queries, q)
	p.mu.Unlock()
	return []any{}, nil
}
func TestFleetHTTPRealServicesRoutesAndSourceQuery(t *testing.T) {
	ctx := context.Background()
	s := policyStore(t)
	u, e := identity.New(s).Create(ctx, "fleet-root", "hash", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	a := auth.Context{RealUser: u, EffectiveUser: u}
	sink := &fleetSink{}
	service, e := monitor.NewFleetService(monitor.FleetOptions{Store: s, Sink: sink, Cache: monitor.NewDashboardCache()})
	if e != nil {
		t.Fatal(e)
	}
	guardCalls := 0
	p := NewPolicy(s, func(*http.Request, auth.Context, string) error { guardCalls++; return nil })
	h, e := NewFleet(FleetOptions{Options: Options{Resolve: func(*http.Request) (auth.Context, error) { return a, nil }, Policy: p}, Fleet: service})
	if e != nil {
		t.Fatal(e)
	}
	request := func(method, path string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/k8s/monitor/fleet/"+path, nil))
		return w
	}
	for _, path := range []string{"filters", "table", "series", "series/batch?metrics=rps,mem", "events", "requests"} {
		w := request("GET", path)
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
		var value map[string]any
		if e = json.Unmarshal(w.Body.Bytes(), &value); e != nil {
			t.Fatal(e)
		}
		w = request("HEAD", path)
		if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
			t.Fatal(path, w.Code, w.Body.String(), w.Header())
		}
	}
	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{{"POST", "table", 405, ""}, {"GET", "table/", 404, "not_found"}, {"GET", "missing", 404, "not_found"}, {"GET", "table?limit=1&limit=2", 400, "duplicate field `limit`"}, {"GET", "table?limit=-1", 400, "limit: invalid digit found in string"}, {"GET", "table?limit=4294967296", 400, "limit: number too large to fit in target type"}, {"GET", "table?limit=", 400, "limit: cannot parse integer from empty string"}, {"GET", "table?window=%ZZ", 400, "bad window '%ZZ'"}, {"GET", "table?window=1h&unused=1&unused=2&scope=attacker", 200, ""}, {"HEAD", "table?limit=x", 400, ""}} {
		w := request(tc.method, tc.path)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.body) || tc.method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	// Required global gate runs before query extraction; source shared auth denies
	// MCP-only/share credentials even if the DTO itself would reject later.
	a.MCPOnly = true
	w := request("GET", "table?limit=x")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "mcp-restricted") {
		t.Fatal(w.Code, w.Body.String())
	}
	a.MCPOnly = false
	viewer, e := identity.New(s).Create(ctx, "fleet-denied", "hash", "Denied", false)
	if e != nil {
		t.Fatal(e)
	}
	a = auth.Context{RealUser: viewer, EffectiveUser: viewer}
	w = request("GET", "table?limit=x")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "requires kubernetes:view") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = access.NewGrantsRepo(s).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	w = request("GET", "table?limit=x")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if guardCalls == 0 {
		t.Fatal("host admission was bypassed")
	}
}
func TestFleetHTTPRequiresActualServices(t *testing.T) {
	if _, e := NewFleet(FleetOptions{}); e == nil {
		t.Fatal("accepted missing service/auth/policy")
	}
}
