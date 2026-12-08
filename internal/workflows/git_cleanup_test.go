package workflows

import (
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"testing"
	"time"
)

func TestSourceGitWorktreeReopenWindowAndSessionPaths(t *testing.T) {
	now, e := chronotime.ParseRFC3339("2026-10-24T12:00:00Z")
	if e != nil {
		t.Fatal(e)
	}
	inside, _ := now.CheckedAdd(chronotime.DeltaFromDuration(-24*time.Hour + time.Nanosecond))
	boundary, _ := now.CheckedAdd(chronotime.DeltaFromDuration(-24 * time.Hour))
	future, _ := now.CheckedAdd(chronotime.DeltaFromDuration(time.Hour))
	if !worktreeReopenWindow(nil, now) || !worktreeReopenWindow(&inside, now) || worktreeReopenWindow(&boundary, now) || !worktreeReopenWindow(&future, now) {
		t.Fatal("source reopen boundary")
	}
	for _, status := range []sessionmodel.Status{sessionmodel.Running, sessionmodel.Working, sessionmodel.Idle} {
		if !worktreeSessionHolds(status, "/owned/run/repo", "/owned/run", false) {
			t.Fatal(status)
		}
	}
	if !worktreeSessionHolds(sessionmodel.Reconnectable, "/owned/run/repo", "/owned/run", true) || worktreeSessionHolds(sessionmodel.Reconnectable, "/owned/run/repo", "/owned/run", false) || worktreeSessionHolds(sessionmodel.Exited, "/owned/run/repo", "/owned/run", true) {
		t.Fatal("source session state")
	}
	if worktreeSessionHolds(sessionmodel.Running, "/owned/run-other/repo", "/owned/run", true) {
		t.Fatal("component prefix treated as descendant")
	}
}

func TestSourceGitCleanupRetainsOnAmbiguousSessionLookup(t *testing.T) {
	_, db := workflowDB(t)
	manager := sessionmanager.New(sessionsrepo.New(db), nil, nil, sessionmanager.Options{
		Home: t.TempDir(), IngestBase: "http://127.0.0.1:1", Isolated: true,
	})
	service := &Service{o: ServiceOptions{Agents: &AgentHost{Manager: manager}, Clock: realClock{}}}
	const sessionID = "fixture-missing"
	run := WorkflowRun{Nodes: []NodeRunState{{Sessions: []string{sessionID}}}}
	ctx := t.Context()
	ownedCheckout := t.TempDir()
	expectKind := func(want core.Kind) {
		t.Helper()
		_, err := manager.Get(ctx, sessionID)
		var failure core.Error
		if !errors.As(err, &failure) || failure.Kind != want {
			t.Fatalf("lookup error = %v, want kind %v", err, want)
		}
	}
	expectKind(core.NotFound)
	if service.gitWorktreesInUse(ctx, run, ownedCheckout) {
		t.Fatal("an absent saved session retained the checkout")
	}
	if err := db.Reader.Close(); err != nil {
		t.Fatal(err)
	}
	expectKind(core.Internal)
	if !service.gitWorktreesInUse(ctx, run, ownedCheckout) {
		t.Fatal("a session lookup failure made the owned checkout eligible for removal")
	}
}
