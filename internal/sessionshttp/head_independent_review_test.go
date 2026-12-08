package sessionshttp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestIndependentSessionFilesHEADRequiresSourceEditGrant(t *testing.T) {
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "private.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if _, e = s.Writer.Exec(`INSERT INTO users(id,username,password_hash,created_at)VALUES('u','u','','2026-10-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	grants := access.NewGrantsRepo(s)
	if e = grants.SetGrants(ctx, "u", []access.Grant{{Feature: access.Agents, Capability: access.View}, {Feature: access.Connections, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	p := NewPolicy(s, func(*http.Request, auth.Context, string) error { return nil })
	a := auth.Context{EffectiveUser: identity.User{ID: "u"}}
	for _, pattern := range []string{"/api/v1/sessions/{id}/files/browse", "/api/v1/sessions/{id}/files/read", "/api/v1/sessions/{id}/network"} {
		t.Run(pattern, func(t *testing.T) {
			if e = p.Authorize(httptest.NewRequest("GET", "/api/v1/sessions/private/files/read", nil), a, pattern); e != nil {
				t.Fatal("source GET View rejected", e)
			}
			if e = p.Authorize(httptest.NewRequest("HEAD", "/api/v1/sessions/private/files/read", nil), a, pattern); e == nil {
				t.Fatal("source policy.rs547-549/625-630 requires feature Edit for files/network HEAD; View-only caller accepted")
			}
		})
	}
	if e = p.Authorize(httptest.NewRequest("HEAD", "/api/v1/sessions/private/slash-commands", nil), a, "/api/v1/sessions/{id}/slash-commands"); e != nil {
		t.Fatal("source slash commands HEAD remains View", e)
	}
	if e = grants.SetGrants(ctx, "u", []access.Grant{{Feature: access.Agents, Capability: access.Edit}, {Feature: access.Connections, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	if e = p.Authorize(httptest.NewRequest("HEAD", "/api/v1/sessions/private/files/read", nil), a, "/api/v1/sessions/{id}/files/read"); e != nil {
		t.Fatal("source Edit caller HEAD rejected", e)
	}
}
