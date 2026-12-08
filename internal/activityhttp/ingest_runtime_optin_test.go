//go:build activity_ingest_runtime && (darwin || linux)

package activityhttp

// Root-only: creates an actual manager-owned private shell session and reads
// its injected token from PTY output. No token maps or provider substitutes.
import (
	"context"
	"net/http/httptest"
	"os"
	"otto/internal/activitymodel"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRuntimeActivityHTTPActualManagerTokenAndCompletionProof(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("OTTO_PROOF_AUTO_TEST", "")
	h, f := fullFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	if _, e := f.store.Writer.Exec(`UPDATE workspaces SET root_path=? WHERE id='ws1'`, root); e != nil {
		t.Fatal(e)
	}
	provider, title := "fixture-private-shell", "Private activity agent"
	session, e := f.manager.Create(ctx, workspaces.Workspace{ID: "ws1", Name: "Private", RootPath: root}, "alice", sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title, Meta: []byte(`{}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `printf 'ACTIVITY_TOKEN:%s:END\n' "$OTTO_INGEST_TOKEN"; while IFS= read -r line; do :; done`}, CWD: &root, Env: [][2]string{{"HOME", home}, {"PATH", "/usr/bin:/bin"}, {"XDG_CONFIG_HOME", filepath.Join(home, "xdg")}}})
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		c, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		if _, e := f.manager.ShutdownAll(c); e != nil {
			t.Error(e)
		}
	}()
	live := f.manager.LiveHandle(session.ID)
	if live == nil {
		t.Fatal("actual child handle absent")
	}
	var token string
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		screen := string(live.Scrollback(100))
		if _, tail, ok := strings.Cut(screen, "ACTIVITY_TOKEN:"); ok {
			if value, _, ok := strings.Cut(tail, ":END"); ok && value != "" {
				token = value
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if token == "" || !f.manager.VerifyIngestToken(session.ID, token) {
		t.Fatal("actual injected manager token missing")
	}
	ingest := func(path, body string) {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Otto-Session", session.ID)
		r.Header.Set("X-Otto-Token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 204 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	ingest(ClaudeIngestPath, `{"hook_event_name":"UserPromptSubmit","prompt":"actual prompt"}`)
	ingest(CodexIngestPath, `{"type":"agent-turn-complete"}`)
	rows, e := f.repo.ListTrail(ctx, session.ID, 500)
	// Source manager.rs:2873 records its own lifecycle before either ingest.
	if e != nil || len(rows) != 3 {
		t.Fatal(rows, e)
	}
	foundPrompt, foundDone, foundStarted := false, false, false
	for _, row := range rows {
		foundStarted = foundStarted || row.Summary == "Session started · "+provider
		foundPrompt = foundPrompt || row.Summary == "actual prompt"
		foundDone = foundDone || row.Summary == "Agent finished responding"
	}
	if !foundPrompt || !foundDone || !foundStarted {
		t.Fatal("positive payloads absent", rows)
	}
	ingest(ClaudeIngestPath, `{"hook_event_name":"PostToolUse","tool_name":"TodoWrite","tool_input":{"todos":[{"content":"actual done","status":"completed"}]}}`)
	tasks, e := f.repo.ListTasks(ctx, session.ID)
	if e != nil || len(tasks) != 1 || tasks[0].Status != activitymodel.TaskStatusCompleted {
		t.Fatal(tasks, e)
	}
	var packs int
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if e = f.store.Reader.QueryRow(`SELECT count(*) FROM proof_packs WHERE work_item_id=?`, session.ID).Scan(&packs); e != nil {
			t.Fatal(e)
		}
		if packs == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if packs != 1 {
		t.Fatal("actual ingest completion did not queue real ProofGate")
	}
	// Manual completion uses the same gate, while JSON/body ownership checks stay
	// in the authenticated route. The completed→completed edge creates no new pack.
	f.actor = auth.Context{EffectiveUser: identity.User{ID: "alice"}}
	r := httptest.NewRequest("PUT", "/api/v1/workspaces/ws1/sessions/"+session.ID+"/tasks", strings.NewReader(`{"tasks":[{"title":"actual done","status":"completed"}]}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
