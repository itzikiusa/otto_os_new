package sessionmcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

// Regression for the actual configured helper PTY cancellation failure. Parent
// cancellation stops new preparations, but cannot authorize leaving a retired
// nonheld generation's durable token/config alive before Store teardown.
func TestCleanupRetiresActualCredentialAfterParentAndCallerCancellation(t *testing.T) {
	f := fixture(t)
	parent, cancel := context.WithCancel(f.ctx)
	svc, err := New(parent, Options{Repo: f.repo, Auth: f.tokens, Settings: f.settings, Launchers: f.l, ToolsBinary: "/fixture/ottod", BaseURL: "http://127.0.0.1:fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	row := f.row(t, "codex", "", json.RawMessage(`{}`))
	prepared, err := svc.Prepare(f.ctx, row, nil)
	if err != nil {
		t.Fatal(err)
	}
	token := envMap(prepared.Env)["OTTO_MCP_TOKEN"]
	if _, err = os.Stat(svc.credsPath(row.ID)); err != nil {
		t.Fatal("actual configured credential file missing")
	}
	cancel()
	if _, err = svc.Prepare(f.ctx, row, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("parent cancellation did not stop preparation", err)
	}
	if err = svc.Cleanup(parent, row.CreatedBy, row.ID); err != nil {
		t.Fatal("retirement inherited canceled execution lifetime", err)
	}
	if _, err = f.tokens.Authenticate(f.ctx, token); err == nil {
		t.Fatal("retired generation retained durable credential")
	}
	if _, err = os.Stat(svc.credsPath(row.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("retired generation retained credential config")
	}
}

func TestCloseFencesAndJoinsActualRetirementDuringCanceledParent(t *testing.T) {
	f := fixture(t)
	parent, cancel := context.WithCancel(f.ctx)
	defer cancel()
	svc, err := New(parent, Options{Repo: f.repo, Auth: f.tokens, Settings: f.settings, Launchers: f.l, ToolsBinary: "/fixture/ottod", BaseURL: "http://127.0.0.1:fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	row := f.row(t, "codex", "", json.RawMessage(`{}`))
	prepared, err := svc.Prepare(f.ctx, row, nil)
	if err != nil {
		t.Fatal(err)
	}
	token := envMap(prepared.Env)["OTTO_MCP_TOKEN"]
	f.store.Writer.SetMaxOpenConns(1)
	connection, err := f.store.Writer.Conn(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	before := f.store.Writer.Stats().WaitCount
	cancel()
	cleaned := make(chan error, 1)
	go func() { cleaned <- svc.Cleanup(parent, row.CreatedBy, row.ID) }()
	deadline := time.Now().Add(2 * time.Second)
	for f.store.Writer.Stats().WaitCount <= before {
		select {
		case err := <-cleaned:
			t.Fatal("cleanup returned before actual durable revocation admission", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("cleanup did not reach actual borrowed database")
		}
		time.Sleep(time.Millisecond)
	}
	closed := make(chan struct{})
	go func() { svc.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close abandoned admitted credential retirement")
	case <-time.After(25 * time.Millisecond):
	}
	if err = svc.Cleanup(f.ctx, row.CreatedBy, row.ID); err == nil {
		t.Fatal("closed service admitted another retirement")
	}
	if err = connection.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-cleaned:
		if err != nil {
			t.Fatal("owned retirement did not complete", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("retirement did not join")
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close failed to join owned retirement")
	}
	if _, err = f.tokens.Authenticate(f.ctx, token); err == nil {
		t.Fatal("joined retirement left actual durable token valid")
	}
	if _, err = f.store.Reader.ExecContext(f.ctx, "SELECT 1"); err != nil {
		t.Fatal("service closed borrowed Store", err)
	}
}
