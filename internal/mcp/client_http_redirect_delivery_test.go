//go:build !otto_mcp_provider_disabled

package mcp

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

type redirectDeliveryFixture func(*http.Request) (*http.Response, error)

func (f redirectDeliveryFixture) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHTTPRedirectFailureDoesNotPermitAnotherOperation(t *testing.T) {
	for _, tc := range []struct {
		label        string
		redirect     bool
		status       int
		notDelivered bool
	}{
		{label: "direct dial refusal", notDelivered: true},
		{label: "redirect followed by dial refusal", redirect: true},
		{label: "direct expired session", status: http.StatusNotFound, notDelivered: true},
		{label: "redirect followed by expired session", redirect: true, status: http.StatusNotFound},
		{label: "ordinary same-origin success", redirect: true, status: http.StatusOK},
	} {
		t.Run(tc.label, func(t *testing.T) {
			var paths []string
			sessionID := "private-fixture-session"
			transport := Transport{Kind: "http", URL: "http://fixture.invalid/registered"}
			client := &http.Client{
				CheckRedirect: sameOriginRedirects(false),
				Transport: redirectDeliveryFixture(func(r *http.Request) (*http.Response, error) {
					paths = append(paths, r.URL.Path)
					if r.Method != http.MethodPost || r.Header.Get("Mcp-Session-Id") != sessionID {
						t.Error("fixture request lost its original operation or session")
					}
					r.Body.Close()
					if tc.redirect && r.URL.Path == "/registered" {
						return &http.Response{Request: r, StatusCode: http.StatusTemporaryRedirect,
							Header: http.Header{"Location": {"/destination"}}, Body: http.NoBody}, nil
					}
					if tc.status == 0 {
						return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("synthetic failed dial")}
					}
					return &http.Response{Request: r, StatusCode: tc.status, Header: http.Header{"Content-Type": {"application/json"}},
						Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`))}, nil
				}),
			}
			session := &liveSession{nextID: 2, http: client, sessionID: &sessionID}
			result, retry, err := session.run(context.Background(), transport, map[string]any{"method": "tools/call"})
			want := "/registered"
			if tc.redirect {
				want += ",/destination"
			}
			if strings.Join(paths, ",") != want || retry != tc.notDelivered {
				t.Fatalf("unexpected transport paths or replay classification: %v, replay=%v", paths, retry)
			}
			if tc.status == http.StatusOK {
				if err != nil || clientObject(result)["ok"] != true {
					t.Fatal("ordinary same-origin redirection reply changed")
				}
			} else if err == nil {
				t.Fatal("failed operation unexpectedly reported success")
			}
		})
	}
}
