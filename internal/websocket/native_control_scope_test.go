package websocket

import (
	"context"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/identity"
	"testing"
	"time"
)

func TestNativeControlChangedUsesExistingSessionOwnerWorkspaceScope(t *testing.T) {
	e, err := events.DecodeEvent([]byte(`{"type":"session_control_changed","session_id":"s","workspace_id":"w","epoch":"9007199254740993","revision":"2"}`))
	if err != nil {
		t.Fatal("control invalidation has no typed decoder:", err)
	}
	e = e.Clone()
	scope, ok := scopeOf(e)
	if !ok || scope.kind != scopeSession || scope.session != "s" || scope.workspace != "w" {
		t.Fatal("new event escaped or bypassed ordinary session scope", scope, ok)
	}
	owner := "owner"
	owners := &fakeOwners{owner: &owner}
	roles := &fakeRoles{allowed: map[auth.Role]bool{auth.Viewer: true}, calls: map[auth.Role]int{}}
	cfg := EventsConfig{Owners: owners, Roles: roles}
	if !allowed(context.Background(), cfg, identity.User{ID: "owner"}, e, newAuthCaches(time.Now())) {
		t.Fatal("authorized existing owner lost native control invalidation")
	}
	if allowed(context.Background(), cfg, identity.User{ID: "other"}, e, newAuthCaches(time.Now())) {
		t.Fatal("workspace viewer received another session's native control state")
	}
	roles.allowed[auth.Viewer] = false
	if allowed(context.Background(), cfg, identity.User{ID: "owner"}, e, newAuthCaches(time.Now())) {
		t.Fatal("owner without current workspace visibility received control event")
	}
}
