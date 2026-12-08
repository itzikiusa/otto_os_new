//go:build !otto_mcp_provider_disabled

package mcp

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHTTPSourceLocalCarveoutAndSameOriginRedirects(t *testing.T) {
	var leaked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Add(1); io.WriteString(w, `{"id":1,"result":{}}`) }))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same":
			http.Redirect(w, r, "/result", 307)
		case "/cross":
			http.Redirect(w, r, other.URL, 307)
		default:
			io.WriteString(w, `{"id":1,"result":{"ok":true}}`)
		}
	}))
	defer server.Close()
	client, err := httpClientFor(context.Background(), server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	for _, tc := range []struct {
		path   string
		status int
	}{{"/same", 200}, {"/cross", 307}} {
		request, _ := http.NewRequest(http.MethodPost, server.URL+tc.path, strings.NewReader(`{"synthetic":"args"}`))
		request.Header.Set("X-API-Key", "synthetic-secret")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.status {
			t.Fatal(response.StatusCode)
		}
	}
	if leaked.Load() != 0 {
		t.Fatal("cross-origin secret/arguments forwarded")
	}
	for _, raw := range []string{"http://169.254.169.254/", "http://[fe80::1]/"} {
		if client, err := httpClientFor(context.Background(), raw, nil); err == nil {
			client.CloseIdleConnections()
			t.Fatalf("non-carveout target allowed %s", raw)
		}
	}
	base, _ := url.Parse("https://mcp.example/a")
	for raw, want := range map[string]bool{"https://MCP.example:443/b": true, "https://attacker.example/a": false, "http://mcp.example/a": false, "https://mcp.example:8443/a": false} {
		other, _ := url.Parse(raw)
		if sameHTTPOrigin(base, other) != want {
			t.Fatal(raw)
		}
	}
}

func TestSingleDeliveryEmptyRequestsAreNotAmbiguouslyReplayed(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		t.Run(method, func(t *testing.T) {
			var deliveries atomic.Int32
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/warm" {
					io.WriteString(w, "ready")
					return
				}
				if r.Header.Get("Idempotency-Key") != "synthetic" {
					t.Error("idempotency header changed")
				}
				if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
					t.Error("empty request wire framing changed")
				}
				deliveries.Add(1)
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				conn.Close()
			}))
			defer peer.Close()
			base := http.DefaultTransport.(*http.Transport).Clone()
			defer base.CloseIdleConnections()
			client := &http.Client{Transport: &singleDeliveryTransport{base: base}, Timeout: time.Second}
			warmClient := &http.Client{Transport: base, Timeout: time.Second}
			response, err := warmClient.Get(peer.URL + "/warm")
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, response.Body)
			response.Body.Close()
			request, err := http.NewRequest(method, peer.URL+"/delivered", nil)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Idempotency-Key", "synthetic")
			response, err = client.Do(request)
			if response != nil {
				response.Body.Close()
			}
			if err == nil {
				t.Fatal("dropped response became success")
			}
			if got := deliveries.Load(); got != 1 {
				t.Fatalf("ambiguous empty %s delivered %d times, want once", method, got)
			}
		})
	}
}
func TestHTTPSourceCapsBeforeStreamEndsAndIncrementalSSEAnswer(t *testing.T) {
	for _, contentType := range []string{"application/json", "text/event-stream"} {
		t.Run(contentType, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", contentType)
				flusher := w.(http.Flusher)
				chunk := strings.Repeat("x", 8192)
				for {
					if _, err := io.WriteString(w, chunk); err != nil {
						return
					}
					flusher.Flush()
					select {
					case <-r.Context().Done():
						return
					default:
					}
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
			response, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_, err = parseHTTPMessage(response, 1, nil)
			if err == nil || !strings.Contains(err.Error(), "size cap") {
				t.Fatal(err)
			}
		})
	}
	replied := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":7,\"method\":\"sampling/createMessage\"}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-replied:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "data: {\"id\":1,\"result\":{\"ok\":true}}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done() // Caller must return on its result before EOF.
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	result, err := parseHTTPMessage(response, 1, func(answer map[string]any) {
		if answer["error"].(map[string]any)["code"] != -32601 {
			t.Error(answer)
		}
		replied <- struct{}{}
	})
	if err != nil || clientObject(result["result"])["ok"] != true {
		t.Fatal(result, err)
	}
}

func TestUnexpectedHTTPStatusDoesNotExposeProviderBody(t *testing.T) {
	response := &http.Response{
		StatusCode: http.StatusBadGateway,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader("fixture-invalid-body with inert private values")),
	}
	message, err := parseHTTPMessage(response, 1, nil)
	if message != nil || err == nil || err.Error() != "http 502 Bad Gateway" {
		t.Fatal("failed transport status must omit untrusted provider error body")
	}
}
