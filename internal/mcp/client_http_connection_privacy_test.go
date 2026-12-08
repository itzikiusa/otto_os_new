//go:build !otto_mcp_provider_disabled

package mcp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
)

type connectionErrorFixtureTransport struct {
	failure error
	calls   int
}

func (f *connectionErrorFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.calls++
	r.Body.Close()
	return nil, f.failure
}

func TestHTTPConnectionFailureOmitsEndpointAndPreservesDeliveryClass(t *testing.T) {
	const privateURL = "http://fixture.invalid/opaque-external-tool-path?opaque=synthetic-query-marker"
	localDetail := errors.New("synthetic-underlying-network-detail")
	for _, tc := range []struct {
		name         string
		failure      error
		cancellation error
		notDelivered bool
	}{
		{name: "unconfirmed delivery", failure: localDetail},
		{name: "known failed dial", failure: &net.OpError{Op: "dial", Net: "tcp", Err: localDetail}, notDelivered: true},
		{name: "canceled", failure: context.Canceled, cancellation: context.Canceled},
		{name: "operation deadline", failure: context.DeadlineExceeded, cancellation: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &connectionErrorFixtureTransport{failure: tc.failure}
			session := &liveSession{nextID: 2, http: &http.Client{Transport: transport}}
			_, notDelivered, err := session.run(context.Background(), Transport{Kind: "http", URL: privateURL},
				map[string]any{"method": "tools/call"})
			if transport.calls != 1 || notDelivered != tc.notDelivered || err == nil {
				t.Fatal("HTTP failure changed its delivery classification")
			}
			for _, private := range []string{"fixture.invalid", "opaque-external-tool-path", "synthetic-query-marker", localDetail.Error()} {
				if strings.Contains(err.Error(), private) {
					t.Fatal("public MCP error included connection details")
				}
			}
			if tc.cancellation != nil && !errors.Is(err, tc.cancellation) {
				t.Fatal("public HTTP error lost cancellation or deadline classification")
			}
		})
	}
}
