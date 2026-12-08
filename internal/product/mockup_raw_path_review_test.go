package product

import (
	"context"
	"otto/internal/agentrun"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"strings"
	"testing"
)

func TestReviewMockupSourceDataRootSpellingReachesOwnedClosedTurn(t *testing.T) {
	m, f := mockupFixture(t)
	ctx := context.Background()
	a, _, _, _, _, e := m.resolveTarget(ctx, f.story, f.user.ID, MockupAssistRequest{})
	if e != nil {
		t.Fatal(e)
	}
	r := m.options.Runtime
	h := r.options.Host
	raw := m.options.Media.options.DataDir + "/."
	manager := sessionmanager.New(sessionsrepo.New(h.options.Store), h.options.Events, m.options.Registry, sessionmanager.Options{DataDir: raw, Home: r.options.Home, Isolated: true})
	turns := agentrun.NewService(manager)
	if e = turns.Close(ctx); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { manager.ShutdownAll(ctx) })
	h.options.Manager = manager
	h.options.Turns = turns
	m.options.Media.options.DataDir = raw
	_, e = m.Assist(ctx, f.user, f.story.ID, MockupAssistRequest{Prompt: "private closed-turn control", MockupID: &a.ID})
	if e == nil || !strings.Contains(e.Error(), "agent turn service is closed") {
		t.Fatalf("source-equivalent raw DataDir spelling was denied before the owned closed-turn boundary: %v", e)
	}
}
