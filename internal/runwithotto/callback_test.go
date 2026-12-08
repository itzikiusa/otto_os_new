package runwithotto

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"otto/internal/netguard"
	"strings"
	"sync/atomic"
	"testing"
)

func callbackFixture(status Status) Run {
	proof := "partial"
	return Run{ID: "run-1", WorkspaceID: "ws-1", Status: status, Title: "Fix the thing", SourceKind: SourceChannel, SourceRef: "thread:abc", Mode: SingleAgent, ProofStatus: &proof, FindingsTotal: 3, FindingsBlocking: 1}
}
func payloadValue(t *testing.T, run Run, key string) any {
	t.Helper()
	p := BuildCallbackPayload(run)
	v, ok := p.Get(key)
	if !ok {
		t.Fatal("missing callback key", key)
	}
	return v
}
func TestSourceCallbackPayloadMarksApprovalGate(t *testing.T) {
	r := callbackFixture(StatusAwaitingApproval)
	for k, want := range map[string]any{"status": "awaiting_approval", "awaiting_approval": true, "terminal": false, "run_id": "run-1", "source_kind": "channel", "findings_total": int64(3), "findings_blocking": int64(1), "has_pr_draft": false, "proof_status": "partial"} {
		if got := payloadValue(t, r, k); got != want {
			t.Fatal(k, got, want)
		}
	}
}
func TestSourceCallbackPayloadMarksCompletedWithDraft(t *testing.T) {
	r := callbackFixture(StatusCompleted)
	draft, approval := `{"title":"x"}`, "approved"
	r.PRDraftJSON = &draft
	r.ApprovalDecision = &approval
	for k, want := range map[string]any{"status": "completed", "terminal": true, "awaiting_approval": false, "has_pr_draft": true, "approval_decision": "approved"} {
		if got := payloadValue(t, r, k); got != want {
			t.Fatal(k, got, want)
		}
	}
}
func TestSourceCallbackPayloadCarriesErrorForFailedRun(t *testing.T) {
	r := callbackFixture(StatusFailed)
	message := "boom"
	r.Error = &message
	for k, want := range map[string]any{"status": "failed", "terminal": true, "error": "boom"} {
		if got := payloadValue(t, r, k); got != want {
			t.Fatal(k, got, want)
		}
	}
}
func TestSourceCallbackRecordsSSRFBlockForLoopback(t *testing.T) {
	s, _, r, _ := runFixture(t)
	url := "http://127.0.0.1:9/cb"
	r.CallbackURL = &url
	s.DeliverCallback(context.Background(), r, nil)
	events, e := s.repo.ListEvents(context.Background(), r.ID)
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, e := range events {
		if e.Kind == "delivery" {
			found = strings.Contains(e.Message, "SSRF") || strings.Contains(strings.ToLower(e.Message), "blocked")
		}
	}
	if !found {
		t.Fatal("actual delivery block event missing", events)
	}
}
func TestSourceCallbackNoopWithoutURL(t *testing.T) {
	s, _, r, _ := runFixture(t)
	s.DeliverCallback(context.Background(), r, nil)
	events, e := s.repo.ListEvents(context.Background(), r.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, e := range events {
		if e.Kind == "delivery" {
			t.Fatal("unexpected delivery event", e)
		}
	}
}

type callbackFixtureResolver struct{}

func (callbackFixtureResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
}
func TestActualCallbackPostsPublicShapeAndRecordsOwnedPeerStatus(t *testing.T) {
	s, _, run, _ := runFixture(t)
	ctx := context.Background()
	run.Status = StatusCompleted
	run.Goal = "private goal excluded"
	var requests atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("wrong callback request")
		}
		var body map[string]any
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		if body["run_id"] != run.ID || body["terminal"] != true || body["goal"] != nil || body["callback_url"] != nil || body["source_ref"] != run.SourceRef {
			t.Error("wrong source public shape")
		}
		w.WriteHeader(201)
	}))
	defer peer.Close()
	_, port, e := net.SplitHostPort(peer.Listener.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	target := "http://callback.example.invalid:" + port + "/result"
	run.CallbackURL = &target
	guard := &netguard.Guard{Resolver: callbackFixtureResolver{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != net.JoinHostPort("8.8.8.8", port) {
			t.Error("unvetted callback dial")
		}
		return (&net.Dialer{}).DialContext(ctx, network, peer.Listener.Addr().String())
	}}
	s.DeliverCallback(ctx, run, guard)
	if requests.Load() != 1 {
		t.Fatal("actual peer not called once", requests.Load())
	}
	events, e := s.repo.ListEvents(ctx, run.ID)
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, event := range events {
		if event.Kind == "delivery" && event.Message == "Callback delivered (201 Created)" {
			found = true
		}
	}
	if !found {
		t.Fatal(events)
	}
}
