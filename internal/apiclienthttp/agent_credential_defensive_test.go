package apiclienthttp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"testing"

	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/netguard"
)

func TestAPI359CredentialClassification(t *testing.T) {
	session := "synthetic-session"
	for _, tc := range []struct {
		name, header, value string
		credential         auth.Context
		wantAgent          bool
		wantProvenance     bool
	}{
		{name: "browser login"},
		{name: "human API token"},
		{name: "human impersonation", credential: auth.Context{RealUser: identity.User{ID: "synthetic-admin"}}},
		{name: "managed session", credential: auth.Context{ManagedSessionID: &session}, wantAgent: true},
		{name: "mcp session", credential: auth.Context{MCPSessionID: &session}, wantAgent: true},
		{name: "restricted mcp", credential: auth.Context{MCPOnly: true}, wantAgent: true},
		{name: "internal mcp", credential: auth.Context{MCPInternal: true}, wantAgent: true},
		{name: "internal mcp repository form", credential: auth.Context{MCPInternal: true, MCPOnly: true, MCPSessionID: &session, ManagedSessionID: &session}, wantAgent: true},
		{name: "session provenance", header: "X-Otto-Session", value: session, wantAgent: true, wantProvenance: true},
		{name: "bridge provenance", header: "X-Otto-Agent", value: "synthetic-bridge", wantAgent: true, wantProvenance: true},
		{name: "non-ASCII hint ignored", header: "X-Otto-Agent", value: "fixture–", credential: auth.Context{MCPInternal: true}, wantAgent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.credential.EffectiveUser = identity.User{ID: "synthetic-effective-user"}
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.header != "" {
				r.Header.Set(tc.header, tc.value)
			}
			if got := isAgentCredential(tc.credential, requestProvenance(r)); got != tc.wantAgent {
				t.Fatalf("credential classification = %t, want %t", got, tc.wantAgent)
			}
			actor := executionActor(r, tc.credential)
			if actor.UserID != tc.credential.EffectiveUser.ID || actor.Agent != tc.wantAgent ||
				actor.Provenance == nil || actor.Provenance.Agent != tc.wantProvenance {
				t.Fatalf("execution changed effective actor or provenance: %+v", actor)
			}
		})
	}
}

type api359NoNetwork struct {
	t *testing.T
}

func (n api359NoNetwork) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	n.t.Error("denied request reached DNS")
	return nil, errors.New("synthetic resolver disabled")
}

func (n api359NoNetwork) Dial(context.Context, string, string) (net.Conn, error) {
	n.t.Error("denied request reached dialing")
	return nil, errors.New("synthetic transport disabled")
}

func (n api359NoNetwork) Proxy(*http.Request) (*url.URL, error) {
	n.t.Error("denied request reached proxy resolution")
	return nil, errors.New("synthetic proxy disabled")
}

func TestAPI359RestrictedRouteDoesNotReachTransport(t *testing.T) {
	h := setupHTTP(t).(*handler)
	observer := api359NoNetwork{t: t}
	executor, err := apiclient.NewExecutorWithOptions(h.repo, h.o.Secrets, h.o.Events, apiclient.ExecutorOptions{
		Guard: &netguard.Guard{Resolver: observer, DialContext: observer.Dial, Proxy: observer.Proxy},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = executor.Close() })
	session := "synthetic-session"
	for _, c := range []struct {
		name       string
		credential auth.Context
	}{
		{name: "restricted mcp", credential: auth.Context{MCPOnly: true}},
		{name: "internal mcp", credential: auth.Context{MCPOnly: true, MCPInternal: true, MCPSessionID: &session, ManagedSessionID: &session}},
		{name: "shared session", credential: auth.Context{Scope: &auth.SessionScope{SessionID: session}}},
		{name: "pending shared session", credential: auth.Context{Scope: &auth.SessionScope{SessionID: session, OTPPending: true}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			opts := h.o
			opts.Executor = executor
			opts.Resolve = func(*http.Request) (auth.Context, error) {
				c.credential.EffectiveUser = identity.User{ID: "root", IsRoot: true}
				return c.credential, nil
			}
			handler, err := New(opts)
			if err != nil {
				t.Fatal(err)
			}
			w := call(handler, http.MethodPost, "/api/v1/workspaces/w1/api-client/execute", "", `{"method":"GET","url":"http://transport-sentinel.invalid/"}`)
			if w.Code != http.StatusForbidden || bodyObject(t, w)["code"] != "forbidden" {
				t.Fatalf("denied request returned HTTP %d", w.Code)
			}
		})
	}
}
