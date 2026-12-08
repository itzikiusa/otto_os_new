package agentrun

import (
	"context"
	"otto/internal/identity"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

func TestOfflineE2EManagedTurnPreservesExistingIDAndCallbackWithoutManager(t *testing.T) {
	s := NewServiceWithOptions(nil, ServiceOptions{OfflineE2E: true, TempDir: t.TempDir()})
	defer s.Close(context.Background())
	existing := "source-existing"
	var ready string
	out, e := s.RunSessionTurnWith(context.Background(), workspaces.Workspace{}, identity.User{}, TurnRequest{ExistingSessionID: &existing, Prompt: "OTTO_TASK: canvas_assist", OnReady: func(id string) { ready = id }}, TurnOptions{})
	if e != nil || out.SessionID != existing || ready != existing || !strings.Contains(out.Reply, "```mermaid") {
		t.Fatal(out, ready, e)
	}
	out, e = s.RunSessionTurn(context.Background(), workspaces.Workspace{}, identity.User{}, TurnRequest{Prompt: "unknown sentinel"})
	if e != nil || out.SessionID == "" || out.Reply != "OK" {
		t.Fatal(out, e)
	}
	s.Close(context.Background())
	if _, e = s.RunSessionTurnWith(context.Background(), workspaces.Workspace{}, identity.User{}, TurnRequest{}, TurnOptions{}); e == nil {
		t.Fatal("closed offline turn admitted")
	}
}

func TestOfflineE2EManagedCloseJoinsActualReadyCallback(t *testing.T) {
	s := NewServiceWithOptions(nil, ServiceOptions{OfflineE2E: true, TempDir: t.TempDir()})
	defer s.Close(context.Background())
	entered, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(returned)
		_, _ = s.RunSessionTurnWith(context.Background(), workspaces.Workspace{}, identity.User{}, TurnRequest{Prompt: "no sentinel", OnReady: func(string) { close(entered); <-release }}, TurnOptions{})
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("ready callback not admitted")
	}
	closed := make(chan struct{})
	go func() { s.Close(context.Background()); close(closed) }()
	select {
	case <-closed:
		close(release)
		t.Fatal("Close ignored admitted offline callback")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close did not join")
	}
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("caller did not return")
	}
}
