package dbviewer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/identity"
)

func TestExplainCreatesActualSessionThenReauthenticatesDelayedHumanInput(t *testing.T) {
	a, db, id, _ := assistantFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, e := db.pool.Writer.Exec(`UPDATE workspaces SET settings_json='{"default_provider":"fixture"}' WHERE id='w'`)
	mustOK(t, e)
	_, e = db.pool.Writer.Exec(`UPDATE user_feature_grants SET capability='edit' WHERE user_id='alice' AND feature='database'`)
	mustOK(t, e)
	user := mustValue(identity.New(db.pool).Get(ctx, "alice"))
	tokens := auth.New(db.pool)
	token := mustValue(tokens.Issue(ctx, user.ID))
	row := mustValue(a.Explain(ctx, id, user, token, ExplainRequest{Content: "PRIVATE_SCHEMA_MARKER", Question: testPtr("private question")}))
	if row.ID == "" || row.Provider != "fixture" || row.WorkspaceID != "w" {
		t.Fatal(row)
	}
	workspace := mustValue(a.workspaces.Get(ctx, "w"))
	path := filepath.Join(workspace.RootPath, "input-seen")
	for !strings.Contains(string(mustReadMaybe(path)), "PRIVATE_SCHEMA_MARKER") {
		select {
		case <-ctx.Done():
			t.Fatal("delayed private PTY input missing")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if !a.o.Manager.IsLive(row.ID) {
		t.Fatal("explain must return live managed session")
	}
	mustOK(t, os.Remove(path))
	secondToken := mustValue(tokens.Issue(ctx, user.ID))
	second := mustValue(a.Explain(ctx, id, user, secondToken, ExplainRequest{Content: "REVOKED_INPUT_MUST_NOT_ARRIVE"}))
	mustOK(t, tokens.Revoke(ctx, secondToken))
	deadline := time.Now().Add(4 * time.Second)
	for {
		db.operations.mu.Lock()
		remaining := db.operations.count
		db.operations.mu.Unlock()
		if remaining == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("delayed input did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if strings.Contains(string(mustReadMaybe(path)), "REVOKED_INPUT_MUST_NOT_ARRIVE") {
		t.Fatal("revoked bearer injected text")
	}
	if !a.o.Manager.IsLive(second.ID) {
		t.Fatal("source leaves session live when delayed input is denied")
	}
}

func mustReadMaybe(path string) []byte { raw, _ := os.ReadFile(path); return raw }
