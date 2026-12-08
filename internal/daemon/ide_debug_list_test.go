package daemon

import (
	"context"
	"testing"

	"otto/internal/auth"
	"otto/internal/identity"
)

func TestLocalDebugListReturnsOnlyAuthorizedOwnerSnapshot(t *testing.T) {
	ctx := context.Background()
	owner := auth.Context{EffectiveUser: identity.User{ID: "session-owner", IsRoot: true}}
	foreign := auth.Context{EffectiveUser: identity.User{ID: "foreign-root", IsRoot: true}}
	plain := auth.Context{EffectiveUser: identity.User{ID: "plain-viewer"}}
	controller := &localDebugController{}
	if empty, err := controller.List(ctx, owner); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty payload = %+v, %v", empty, err)
	}
	controller.active = &localDebugSession{
		owner: owner.EffectiveUser.ID, snapshot: localDebugSnapshot{
			ID: "fixture-local-debug", State: "paused", TargetRoot: "/fixture-project", Revision: 4,
		},
	}
	if sessions, err := controller.List(ctx, owner); err != nil || len(sessions) != 1 ||
		sessions[0].TargetRoot != "/fixture-project" || sessions[0].Revision != 4 {
		t.Fatalf("owner payload = %+v, %v", sessions, err)
	}
	if sessions, err := controller.List(ctx, foreign); err != nil || sessions == nil || len(sessions) != 0 {
		t.Fatalf("foreign payload = %+v, %v", sessions, err)
	}
	if _, err := controller.List(ctx, plain); err == nil {
		t.Fatal("unauthorized principal was admitted")
	}
}
