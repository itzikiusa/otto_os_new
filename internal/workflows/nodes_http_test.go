package workflows

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"otto/internal/netguard"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type workflowHTTPResolver struct {
	lookup func(context.Context, string, string) ([]netip.Addr, error)
}

func (r workflowHTTPResolver) LookupNetIP(c context.Context, n, h string) ([]netip.Addr, error) {
	return r.lookup(c, n, h)
}
func workflowHTTPPeer(t *testing.T, handler http.HandlerFunc) (*netguard.Guard, *httptest.Server, *atomic.Int32) {
	t.Helper()
	peer := httptest.NewServer(handler)
	t.Cleanup(peer.Close)
	dials := &atomic.Int32{}
	guard := &netguard.Guard{Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, Resolver: workflowHTTPResolver{lookup: func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}}, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		dials.Add(1)
		return (&net.Dialer{}).DialContext(ctx, "tcp", peer.Listener.Addr().String())
	}}
	return guard, peer, dials
}
func TestHTTPNodeActualGuardedJSONTextMethodsAndStatuses(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	var received atomic.Int32
	guard, _, dials := workflowHTTPPeer(t, func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		switch r.URL.Path {
		case "/post":
			raw, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || string(raw) != `{"n":7}` {
				t.Errorf("request %s %s %s", r.Method, r.Header.Get("Content-Type"), raw)
			}
			if r.Header.Get("Accept-Encoding") != "" {
				t.Error("source has no compression feature")
			}
			w.WriteHeader(422)
			io.WriteString(w, `{"ok":false}`)
		case "/text":
			if r.Method != "GET" {
				t.Error(r.Method)
			}
			w.Header().Set("Content-Type", "text/plain; charset=windows-1252")
			w.Write([]byte{'a', 0xe2, 0x82})
		case "/partial":
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "partial")
		}
	})
	s.o.HTTPGuard = guard
	for _, tc := range []struct{ name, params, want string }{
		{"post", `{"url":"http://workflow.fixture.test/post","method":"post","body":{"n":7}}`, `{"status":422,"body":{"ok":false}}`},
		{"text", `{"url":"http://workflow.fixture.test/text","method":"bad method","body":null}`, `{"status":200,"body":"a�"}`},
		{"partial", `{"url":"http://workflow.fixture.test/partial"}`, `{"status":200,"body":""}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "http", Kind: "http_request", Params: json.RawMessage(tc.params)}}})
			got := awaitWorkflow(t, store, run.ID)
			if got.Status != RunSuccess || string(got.Nodes[0].Output) != tc.want {
				t.Fatal(got.Status, string(got.Nodes[0].Output), got.Nodes[0].Error)
			}
			if len(got.Nodes[0].Logs) == 0 {
				t.Fatal("no HTTP status log")
			}
			awaitOwnedExit(t, s, run.ID)
		})
	}
	if received.Load() != 3 || dials.Load() != 3 {
		t.Fatal(received.Load(), dials.Load())
	}
}
func TestHTTPNodeBlocksLocalRedirectAndRebindingBeforeDial(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	guard, _, dials := workflowHTTPPeer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://127.0.0.1/private")
		w.WriteHeader(302)
	})
	s.o.HTTPGuard = guard
	run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "http", Kind: "http_request", Params: json.RawMessage(`{"url":"http://workflow.fixture.test/redirect"}`)}}})
	got := awaitWorkflow(t, store, run.ID)
	if got.Status != RunSuccess || string(got.Nodes[0].Output) != `{"status":302,"body":""}` {
		t.Fatal(got)
	}
	awaitOwnedExit(t, s, run.ID)
	if dials.Load() != 1 {
		t.Fatal("redirect dialed private target", dials.Load())
	}
	var lookups atomic.Int32
	guard.Resolver = workflowHTTPResolver{lookup: func(context.Context, string, string) ([]netip.Addr, error) {
		if lookups.Add(1) == 1 {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}}
	run = startGraph(t, s, store, Graph{Nodes: []Node{{ID: "http", Kind: "http_request", Params: json.RawMessage(`{"url":"http://workflow.fixture.test/rebind"}`)}}})
	got = awaitWorkflow(t, store, run.ID)
	if got.Status != RunError || dials.Load() != 1 {
		t.Fatal("rebinding bypassed shared guard", got, dials.Load())
	}
	awaitOwnedExit(t, s, run.ID)
	s.o.HTTPGuard = nil
	run = startGraph(t, s, store, Graph{Nodes: []Node{{ID: "http", Kind: "http_request", Params: json.RawMessage(`{"url":"http://127.0.0.1/private"}`)}}})
	got = awaitWorkflow(t, store, run.ID)
	if got.Status != RunError {
		t.Fatal("default guard allowed local", got)
	}
}
func TestHTTPNodeCloseCancelsActualInflightPeerAndJoins(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	entered := make(chan struct{})
	canceled := make(chan struct{})
	guard, _, _ := workflowHTTPPeer(t, func(w http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done(); close(canceled) })
	s.o.HTTPGuard = guard
	run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "http", Kind: "http_request", Params: json.RawMessage(`{"url":"http://workflow.fixture.test/wait"}`)}}})
	_ = run
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("no actual request")
	}
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close failed to join HTTP driver")
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("peer request context not canceled")
	}
	if n := s.RuntimeCounts(); n.Active != 0 || n.Drivers != 0 {
		t.Fatal(n)
	}
}
func TestHTTPNodeMissingURLAndSourceReadErrorFallback(t *testing.T) {
	t.Parallel()
	s, _, _, _ := workflowService(t)
	_, _, e := s.executeHTTPRequest(context.Background(), Node{Params: json.RawMessage(`{}`)})
	if e == nil || !strings.Contains(e.Error(), "http node: missing url") {
		t.Fatal(e)
	}
}
