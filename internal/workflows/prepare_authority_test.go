package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/issues"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrepareAccountsUseSourceExplicitOwnThenAllOrdering(t *testing.T) {
	t.Parallel()
	_, store, h := prepareService(t)
	ctx := context.Background()
	if e := store.db.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`INSERT INTO users(id,username,password_hash,created_at) VALUES('other','other-fixture','none','2026-01-01T00:00:00Z')`)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	create := func(user string, p issues.IssueProviderKind, stamp string) issues.IssueAccount {
		a, e := h.Issues.CreateAccount(ctx, issues.NewIssueAccount{UserID: user, Provider: p, Label: "private", TokenRef: "missing", BaseURL: "http://127.0.0.1:1/never"})
		if e != nil {
			t.Fatal(e)
		}
		if _, e := store.db.Writer.ExecContext(ctx, "UPDATE issue_accounts SET created_at=? WHERE id=?", stamp, a.ID); e != nil {
			t.Fatal(e)
		}
		return a
	}
	foreign := create("other", issues.Jira, "2026-01-01T00:00:00Z")
	first := create("u", issues.Linear, "2026-01-02T00:00:00Z")
	second := create("u", issues.Jira, "2026-01-03T00:00:00Z")
	rows, e := ResolveJiraAccounts(ctx, h.Issues, "u", nil)
	if e != nil || len(rows) != 2 || rows[0].ID != first.ID || rows[1].ID != second.ID {
		t.Fatal(rows, e)
	}
	id := " " + foreign.ID + " "
	rows, e = ResolveJiraAccounts(ctx, h.Issues, "u", &id)
	if e != nil || len(rows) != 1 || rows[0].ID != foreign.ID {
		t.Fatal("source explicit id acquired extra owner restriction", rows, e)
	}
	rows, e = ResolveJiraAccounts(ctx, h.Issues, "no-account-owner", nil)
	if e != nil || len(rows) != 3 || rows[0].ID != foreign.ID {
		t.Fatal(rows, e)
	}
}

func TestPrepareWarningsRequiredFailureAndNoTicketNeedNoAgent(t *testing.T) {
	t.Parallel()
	s, store, _ := prepareService(t)
	ctx := context.Background()
	for _, tc := range []struct {
		params, input string
		fail, noKey   bool
	}{
		{`{}`, `{"jira_ticket":"N/A"}`, false, true},
		{`{"prompt":"  "}`, `{}`, false, true},
		{`{"key":"AB-1"}`, `{}`, false, false},
		{`{"key":"AB-1","require":"true"}`, `{}`, false, false},
		{`{"key":"AB-1","require":true}`, `{}`, true, false},
	} {
		wf, e := store.Create(ctx, "w", "Prepare warning", "", "", Graph{Nodes: []Node{{ID: "context", Kind: "prepare_context", Params: json.RawMessage(tc.params)}}}, "u")
		if e != nil {
			t.Fatal(e)
		}
		r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(tc.input)})
		if e != nil {
			t.Fatal(e)
		}
		got := awaitWorkflow(t, store, r.ID)
		awaitOwnedExit(t, s, r.ID)
		if len(got.Nodes[0].Sessions) != 0 {
			t.Fatal("whitespace or no agent prompt launched a session", got)
		}
		if tc.fail {
			want := `invalid: prepare_context: required Jira fetch failed: {"found": Bool(true), "key": String("AB-1"), "fetched": Bool(false), "error": String("no Jira account configured")}`
			if got.Status != RunError || got.Nodes[0].Error == nil || *got.Nodes[0].Error != want {
				t.Fatal(got)
			}
		} else if got.Status != RunSuccess {
			t.Fatal(got)
		}
		if tc.noKey {
			if string(got.Nodes[0].Output) != `{"jira":{"found":false}}` {
				t.Fatal(string(got.Nodes[0].Output))
			}
			continue
		}
		b, e := os.ReadFile(filepath.Join(s.o.DataDir, "workflow-context", r.ID, "jira-AB-1.md"))
		want := "# ⚠ Could not fetch AB-1\n\nno Jira account configured\n\nProceed from the prompt/instructions; treat ticket details as UNAVAILABLE.\n"
		if e != nil || string(b) != want {
			t.Fatal(string(b), e)
		}
	}
}

func TestPrepareCloseCancelsAndJoinsActualIssueFetch(t *testing.T) {
	t.Parallel()
	s, store, h := prepareService(t)
	ctx := context.Background()
	entered := make(chan struct{})
	released := make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done(); close(released) }))
	defer peer.Close()
	if e := h.Secrets.Put("fixture-ref", "fixture-token"); e != nil {
		t.Fatal(e)
	}
	a, e := h.Issues.CreateAccount(ctx, issues.NewIssueAccount{UserID: "u", Provider: issues.Jira, TokenRef: "fixture-ref", BaseURL: peer.URL})
	if e != nil {
		t.Fatal(e)
	}
	params, _ := json.Marshal(map[string]any{"key": "AB-1", "account_id": a.ID})
	wf, e := store.Create(ctx, "w", "Canceled prepare", "", "", Graph{Nodes: []Node{{ID: "context", Kind: "prepare_context", Params: params}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)}); e != nil {
		t.Fatal(e)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("private real issue fetch not entered")
	}
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("workflow close did not join canceled issue fetch")
	}
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("actual HTTP request still active")
	}
	if _, e := store.List(ctx, "w"); e != nil && strings.Contains(e.Error(), "closed") {
		t.Fatal("borrowed DB closed", e)
	}
}
