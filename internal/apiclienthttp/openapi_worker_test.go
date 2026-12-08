package apiclienthttp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/apiclient"
)

func TestProtocolOpenAPIExporterOmitsAuthAndDeclinesCleanly(t *testing.T) {
	col := apiclient.Collection{ID: "col-1", Name: "Public Orders"}
	reqs := []apiclient.Request{{
		ID:       "req-1",
		Name:     "Get Order",
		Method:   "GET",
		URL:      "https://api.example.test/v1/orders",
		BodyMode: "none",
		Auth:     map[string]any{"type": "bearer", "token": "must-never-cross-pipe"},
	}}
	var seenFrame string
	exp := NewProtocolOpenAPIExporter(func(_ context.Context, frame []byte) ([]byte, error) {
		seenFrame = string(frame)
		reply, _ := json.Marshal(map[string]any{
			"version": 1,
			"output":  apiclient.CollectionToOpenAPI(col, reqs),
		})
		return append(reply, '\n'), nil
	})
	doc, err := exp(context.Background(), col, reqs)
	if err != nil || doc == nil {
		t.Fatalf("expected valid OpenAPI doc, err=%v doc=%v", err, doc)
	}
	if strings.Contains(seenFrame, "must-never-cross-pipe") || strings.Contains(seenFrame, `"auth"`) {
		t.Fatalf("worker frame leaked auth field/secret: %s", seenFrame)
	}

	// Same-PID worker decline (empty output or error) returns error so caller falls back to native export.
	declined := NewProtocolOpenAPIExporter(func(_ context.Context, _ []byte) ([]byte, error) {
		return []byte(`{"version":1,"output":null}` + "\n"), nil
	})
	if _, err := declined(context.Background(), col, reqs); err == nil {
		t.Fatal("expected declined worker response to return error for native fallback")
	}
}

func TestProtocolOpenAPIExporterStripsSensitiveHeadersMatchesNative(t *testing.T) {
	col := apiclient.Collection{ID: "col-hdrs", Name: "Orders API"}
	sensitive := []struct {
		label string
		key   string
		val   string
	}{
		{"authorization", "Authorization", "Bearer syn-pipe-auth-01"},
		{"x_api_key_mixed", "X-Api-Key", "syn-pipe-apikey-01"},
		{"x_api_key_lower", "x-api-key", "syn-pipe-apikey-02"},
		{"x_api_key_upper", "X-API-KEY", "syn-pipe-apikey-03"},
		{"proxy_authorization", "Proxy-Authorization", "Basic syn-pipe-proxy-01"},
		{"cookie", "Cookie", "sid=syn-pipe-cookie-01"},
		{"cookie2", "Cookie2", "sid=syn-pipe-cookie2-01"},
		{"set_cookie", "Set-Cookie", "sid=syn-pipe-setcookie-01"},
		{"www_authenticate", "WWW-Authenticate", "Bearer realm=syn-pipe-wwwauth-01"},
		{"x_auth_token", "X-Auth-Token", "syn-pipe-token-01"},
		{"x_client_secret", "X-Client-Secret", "syn-pipe-secret-01"},
	}
	headers := make([]any, 0, len(sensitive)+2)
	headers = append(headers,
		map[string]any{"key": "X-Trace", "value": "trace-ok", "enabled": true},
		map[string]any{"key": "X-Request-Id", "value": "req-id-ok", "enabled": true},
	)
	for _, s := range sensitive {
		headers = append(headers, map[string]any{"key": s.key, "value": s.val, "enabled": true})
	}
	origLen := len(headers)
	reqs := []apiclient.Request{{
		ID:       "req-hdrs",
		Name:     "List Orders",
		Method:   "GET",
		URL:      "https://api.example.test/v1/orders",
		Headers:  headers,
		BodyMode: "none",
	}}
	var seenFrame string
	exp := NewProtocolOpenAPIExporter(func(_ context.Context, frame []byte) ([]byte, error) {
		seenFrame = string(frame)
		// Decode using the real openAPIWorkerRequest wire schema (which omits
		// collection/request IDs and Auth) so the stub matches the actual worker contract.
		var wire openAPIWorkerRequest
		if err := json.Unmarshal(frame, &wire); err != nil {
			return nil, err
		}
		projectedReqs := make([]apiclient.Request, 0, len(wire.Input.Requests))
		for _, r := range wire.Input.Requests {
			projectedReqs = append(projectedReqs, apiclient.Request{
				Name:     r.Name,
				Method:   r.Method,
				URL:      r.URL,
				Headers:  r.Headers,
				Query:    r.Query,
				BodyMode: r.BodyMode,
				Body:     r.Body,
				Extras:   r.Extras,
			})
		}
		reply, err := json.Marshal(map[string]any{
			"version": 1,
			"output":  apiclient.CollectionToOpenAPI(apiclient.Collection{Name: wire.Input.Collection.Name}, projectedReqs),
		})
		if err != nil {
			return nil, err
		}
		return append(reply, '\n'), nil
	})
	doc, err := exp(context.Background(), col, reqs)
	if err != nil || doc == nil {
		t.Fatalf("expected OpenAPI doc, err=%v", err)
	}
	for _, s := range sensitive {
		if strings.Contains(seenFrame, s.val) {
			t.Fatalf("worker stdin frame leaked sensitive header category=%s", s.label)
		}
	}
	if !strings.Contains(seenFrame, "X-Trace") || !strings.Contains(seenFrame, "X-Request-Id") {
		t.Fatal("worker stdin frame dropped harmless headers")
	}
	workerBytes, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	nativeBytes, err := json.Marshal(apiclient.CollectionToOpenAPI(col, reqs))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(workerBytes, nativeBytes) {
		t.Fatal("worker OpenAPI output diverged from native CollectionToOpenAPI")
	}
	if gotHeaders, ok := reqs[0].Headers.([]any); !ok || len(gotHeaders) != origLen {
		t.Fatalf("worker projection mutated caller Headers slice: len=%d want=%d", len(gotHeaders), origLen)
	}
}
