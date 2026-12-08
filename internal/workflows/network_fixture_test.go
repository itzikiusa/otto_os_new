package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"otto/internal/netguard"
	"strings"
	"testing"
)

func TestPrivateServiceFixtureRefusesUnconfiguredHTTPNetwork(t *testing.T) {
	s, store, _, _ := workflowService(t)
	if s.o.HTTPGuard == nil {
		t.Fatal("private fixture lacks actual refusing guard")
	}
	run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "request", Kind: "http_request", Params: json.RawMessage(`{"url":"http://unexpected.fixture.test"}`)}}})
	got := awaitWorkflow(t, store, run.ID)
	if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "private workflow fixture network unavailable") {
		t.Fatal(got)
	}
	if e := s.o.HTTPGuard.CheckURL(context.Background(), "http://127.0.0.1/"); e == nil {
		t.Fatal("fixture guard bypassed literal SSRF check")
	}
}

// Unit defaults retain the actual SSRF guard but refuse all hostname discovery.
// Explicit private-peer tests override only with their own pinned fixture guard.
func unitServiceOptions(o ServiceOptions) ServiceOptions {
	if o.HTTPGuard == nil {
		o.HTTPGuard = &netguard.Guard{Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, Resolver: workflowHTTPResolver{lookup: func(context.Context, string, string) ([]netip.Addr, error) {
			return nil, errors.New("private workflow fixture network unavailable")
		}}}
	}
	return o
}
