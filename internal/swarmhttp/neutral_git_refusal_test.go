package swarmhttp

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
)

func TestSwarmHTTPNeutralGitPreservesWorkspaceStateAndPermissions(t *testing.T) {
	w := httpFixture(t)
	o := w.options
	store := o.Runtime.Bindings().Store
	o.RepoReader = NewNeutralRepoReader(store)
	h, err := New(o)
	if err != nil {
		t.Fatalf("neutral swarmhttp.New failed: %v", err)
	}
	if !o.RepoReader.UsesStore(store) {
		t.Fatal("expected neutral reader to match bound store")
	}
	if _, err := o.RepoReader.ListWorkspaceRepos(context.Background(), "ws-any"); !errors.Is(err, ErrGitCapabilityUnavailable) {
		t.Fatalf("expected ErrGitCapabilityUnavailable, got %v", err)
	}
	// Unauthenticated request to a non-Git Swarm route still enforces auth/permissions cleanly.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/v1/swarm/presets", nil)
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("expected 401 auth enforcement on neutral swarm handler, got %d", rec.Code)
	}
	if live := o.Runtime.Bindings().Manager.LiveCount(); live != 0 {
		t.Fatalf("neutral swarm HTTP launched %d unexpected processes", live)
	}
}
