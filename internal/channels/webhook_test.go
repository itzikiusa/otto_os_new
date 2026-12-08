package channels

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"otto/internal/channelmodel"
	"otto/internal/netguard"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type privateResolver struct{}

func (privateResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
}
func privateWebhook(t *testing.T, handler http.Handler) (*WebhookAdapter, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	guard := &netguard.Guard{Resolver: privateResolver{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "8.8.8.8:80" {
			t.Errorf("unvetted dial %q", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	u := "http://private-fixture.example/callback"
	return newWebhookAdapter(&u, guard), server
}
func TestSourceWebhookNoCallbackNoopsAndChannel(t *testing.T) {
	for _, u := range []*string{nil, func() *string { s := "  \t "; return &s }()} {
		a := NewWebhookAdapter(u)
		if a.Channel() != channelmodel.Webhook || a.SupportsTyping() {
			t.Fatal("source channel/typing")
		}
		ctx := context.Background()
		if id, e := a.Send(ctx, "c", nil, "x"); e != nil || id != "" {
			t.Fatal(id, e)
		}
		if id, e := a.SendFormatted(ctx, "c", nil, "x"); e != nil || id != "" {
			t.Fatal(id, e)
		}
		if id, e := a.SendNotice(ctx, "c", nil, "error"); e != nil || id != "" {
			t.Fatal(id, e)
		}
		if e := a.Edit(ctx, "c", "1", "x"); e != nil {
			t.Fatal(e)
		}
		if e := a.Upload(ctx, "c", nil, "f.md", []byte("data")); e != nil {
			t.Fatal(e)
		}
		if e := a.Typing(ctx, "c"); e != nil {
			t.Fatal(e)
		}
	}
}
func TestSourceWebhookRealGuardBlocksLoopbackIncludingNotice(t *testing.T) {
	var seen atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen.Add(1) }))
	defer server.Close()
	a := NewWebhookAdapter(&server.URL)
	for _, notice := range []bool{false, true} {
		var e error
		if notice {
			_, e = a.SendNotice(context.Background(), "c", nil, "failure")
		} else {
			_, e = a.SendFormatted(context.Background(), "c", nil, "hi")
		}
		if e == nil || !strings.Contains(e.Error(), "webhook callback blocked:") {
			t.Fatal(e)
		}
	}
	if seen.Load() != 0 {
		t.Fatal("SSRF reached loopback")
	}
}
func TestSourceWebhookActualPayloadsBinaryAndSuppressedActivity(t *testing.T) {
	var mu sync.Mutex
	payloads := []map[string]any{}
	a, _ := privateWebhook(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			t.Error(r.Method, r.Header)
		}
		var v map[string]any
		if e := json.NewDecoder(r.Body).Decode(&v); e != nil {
			t.Error(e)
		}
		mu.Lock()
		payloads = append(payloads, v)
		mu.Unlock()
		w.WriteHeader(204)
	}))
	ctx := context.Background()
	_, _ = a.Send(ctx, "c", nil, "suppressed")
	_ = a.Edit(ctx, "c", "id", "suppressed")
	thread := "private-thread"
	if _, e := a.SendFormatted(ctx, "c", &thread, "<private> & reply"); e != nil {
		t.Fatal(e)
	}
	content := []byte{0, 0xff, 0x80, 3}
	if e := a.Upload(ctx, "c", nil, "raw.bin", content); e != nil {
		t.Fatal(e)
	}
	if _, e := a.SendNotice(ctx, "c", nil, "private failure"); e != nil {
		t.Fatal(e)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(payloads) != 3 || payloads[0]["kind"] != "reply" || payloads[0]["thread"] != thread || payloads[0]["text"] != "<private> & reply" || payloads[1]["kind"] != "file" || payloads[1]["content_base64"] != base64.StdEncoding.EncodeToString(content) || payloads[1]["thread"] != nil || payloads[2]["kind"] != "error" {
		t.Fatal(payloads)
	}
}
func TestSourceWebhookHTTPFailureAndCanceledRequest(t *testing.T) {
	var n atomic.Int32
	a, _ := privateWebhook(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.Add(1); w.WriteHeader(503) }))
	if _, e := a.SendFormatted(context.Background(), "c", nil, "reply"); e == nil || !strings.Contains(e.Error(), "503") {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := a.SendFormatted(ctx, "c", nil, "canceled"); e == nil {
		t.Fatal("canceled send accepted")
	}
	if n.Load() != 1 {
		t.Fatal(n.Load())
	}
}
