//go:build canvas_runtime

package canvas

// Root-only opt-in execution: every spawned executable, HOME, workspace,
// transcript/reply artifact and DB belongs to this private fixture. These tests
// do not resolve or run an installed/commercial agent or the source daemon.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/workspaces"
)

func actualCanvasRuntimeFixture(t *testing.T) (*canvasHTTPFixture, *Assist, AssistOptions) {
	t.Helper()
	f := canvasHTTPSetup(t)
	home, data := t.TempDir(), t.TempDir()
	script := filepath.Join(t.TempDir(), "private-canvas-agent")
	diagnostic := filepath.Join(home, "private-fixture-input.log")
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	reply, err := json.Marshal(struct {
		Reply string `json:"reply"`
	}{Reply: "```mermaid\nflowchart LR\n X-->Y\n```"})
	if err != nil {
		t.Fatal(err)
	}
	body := "#!/bin/sh\ndiag=" + quote(diagnostic) + "\nexec 2>> \"$diag\"\nprintf 'START cwd=%s\\n' \"$PWD\" >> \"$diag\"\n" + `
printf 'private canvas ready\n'
count=0
hang=0
while IFS= read -r line; do
 printf 'READ <%s>\n' "$line" >> "$diag"
 case "$line" in *CANVAS_HANG*) hang=1 ;; esac
 case "$line" in
 *'OTTO FINAL REPLY:'*)
  path=$(printf '%s' "$line" | /usr/bin/sed 's/.*atomically rename it to \([^ ]*\) as your FINAL.*/\1/')
  printf 'MARKER reply=%s\n' "$path" >> "$diag"
  count=$((count+1))
  printf 'STATE count=%s hang=%s\n' "$count" "$hang" >> "$diag"
  if [ -f canvas.d2 ]; then
   printf 'direction: right\na -> b: native-%s\n' "$count" > canvas.d2
  else
   printf 'flowchart LR\n X-->Y\n' > canvas.mermaid
  fi
  printf 'SOURCE_WRITE status=%s\n' "$?" >> "$diag"
  printf 'PRIVATE_CANVAS_WROTE\n'
  printf 'BEFORE_WAIT hang=%s\n' "$hang" >> "$diag"
  while [ "$hang" = 1 ] && [ ! -f release-fixture ]; do /bin/sleep 0.05; done
  printf 'AFTER_WAIT\n' >> "$diag"
  printf '%s' ` + quote(string(reply)) + ` > "$path.tmp"
  printf 'REPLY_WRITE status=%s\n' "$?" >> "$diag"
  /bin/mv "$path.tmp" "$path"
  printf 'REPLY_RENAME status=%s\n' "$?" >> "$diag"
  /bin/cp "$path" "$diag.reply"
  printf 'private canvas reply complete\n'
 ;;
 esac
done
`
	// Marshal the payload, then quote the complete bytes as one shell argument.
	// Handwritten JSON string escaping produced invalid literal newline bytes
	// in the first actual private-PTY gate; retain its diagnostic evidence.
	if e := os.WriteFile(script, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: script, Args: []string{"fresh", "{sid}"}, ResumeArgs: []string{"resume", "{sid}"}}}, meta.Host{LookupEnv: func(k string) (string, bool) {
		switch k {
		case "HOME":
			return home, true
		case "PATH":
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(f.store), f.bus, registry, sessionmanager.Options{Home: home, DataDir: data, Isolated: true})
	runs := agentrun.NewService(manager)
	providers, e := providerresolve.New(f.store, registry)
	if e != nil {
		t.Fatal(e)
	}
	if e = settings.New(f.store).Put(context.Background(), settings.DefaultProviderKey, json.RawMessage(`"fixture"`)); e != nil {
		t.Fatal(e)
	}
	o := AssistOptions{Repo: f.repo, Manager: manager, Runs: runs, Workspaces: workspaces.New(f.store), Providers: providers, Trust: sessionmanager.NewTrustStore(home), Roles: access.NewRoleChecker(f.store), Events: f.bus, DataDir: data}
	s, e := NewAssist(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if t.Failed() {
			// Explicit private fixture content only: no env, tokens or unrelated
			// processes. Keep diagnostics bounded even after canceled cleanup.
			if raw, e := os.ReadFile(diagnostic); e == nil {
				if len(raw) > 6000 {
					raw = raw[len(raw)-6000:]
				}
				t.Logf("private fixture input tail: %q", raw)
			} else {
				t.Logf("private fixture input: %v", e)
			}
			if raw, e := os.ReadFile(diagnostic + ".reply"); e == nil {
				if len(raw) > 2000 {
					raw = raw[:2000]
				}
				var value map[string]string
				parseErr := json.Unmarshal(raw, &value)
				t.Logf("private published reply bytes=%q decoded=%q parse=%v", raw, value["reply"], parseErr)
			}
			dctx, dcancel := context.WithTimeout(context.Background(), 2*time.Second)
			rows, e := f.store.Reader.QueryContext(dctx, `SELECT id,cwd,status,meta_json FROM sessions WHERE provider='fixture' ORDER BY rowid DESC LIMIT 4`)
			if e == nil {
				for rows.Next() {
					var id, cwd, status, metadata string
					if e := rows.Scan(&id, &cwd, &status, &metadata); e != nil {
						t.Log(e)
						break
					}
					if len(metadata) > 1500 {
						metadata = metadata[:1500]
					}
					t.Logf("private session id=%s cwd=%s status=%s meta=%s", id, cwd, status, metadata)
					if h := manager.LiveHandle(id); h != nil {
						lines := h.ScreenRows()
						text := strings.Join(lines, "\n")
						if len(text) > 3000 {
							text = text[len(text)-3000:]
						}
						t.Logf("private live screen tail: %q", text)
					}
				}
				rows.Close()
			} else {
				t.Logf("private row diagnostic: %v", e)
			}
			dcancel()
		}
		s.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if e := runs.Close(ctx); e != nil {
			t.Error(e)
			return
		}
		if _, e := manager.ShutdownAll(ctx); e != nil {
			t.Error(e)
		}
	})
	return f, s, o
}
func actualFixtureScene(t *testing.T, f *canvasHTTPFixture) Scene {
	t.Helper()
	s, e := f.repo.Create(context.Background(), NewScene{WorkspaceID: "w1", CreatedBy: "u1", Title: "private scene", Provider: "fixture", DocJSON: `{"format":"d2","source":"direction: right\n"}`})
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func TestCanvasRuntimeActualPTYScenePersistsAndResumes(t *testing.T) {
	f, s, o := actualCanvasRuntimeFixture(t)
	scene := actualFixtureScene(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sub := f.bus.Subscribe()
	defer sub.Close()
	for i, want := range []string{"native-1", "native-2"} {
		result, e := s.Scene(ctx, f.users["editor"], scene.ID, AssistReq{Prompt: "edit the private canvas"})
		if e != nil || result.D2 == nil || !strings.Contains(*result.D2, want) {
			t.Fatalf("turn %d result=%+v error=%v", i, result, e)
		}
		row, e := f.repo.Get(ctx, scene.ID)
		if e != nil || row.SessionID == nil || !strings.Contains(row.DocJSON, want) {
			t.Fatal(row, e)
		}
		if !o.Manager.IsLive(*row.SessionID) {
			t.Fatal("successful assist lost resumable actual PTY")
		}
	}
	started, updated := 0, 0
	for {
		event, e := sub.TryRecv()
		if e != nil {
			break
		}
		switch event.(type) {
		case events.CanvasSessionStarted:
			started++
		case events.CanvasUpdated:
			updated++
		}
	}
	if started != 2 || updated < 2 {
		t.Fatal(started, updated)
	}
}
func TestCanvasRuntimePreviewKillsActualSessionAndRemovesScratch(t *testing.T) {
	f, s, o := actualCanvasRuntimeFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	result, e := s.Preview(ctx, f.users["editor"], AssistReq{Prompt: "preview private", WorkspaceID: ptr("w1")})
	if e != nil || result.Mermaid == nil || !strings.Contains(*result.Mermaid, "X-->Y") {
		t.Fatal(result, e)
	}
	dirs, e := os.ReadDir(filepath.Join(o.DataDir, "canvas", "preview"))
	if e != nil || len(dirs) != 0 || o.Manager.LiveCount() != 0 {
		t.Fatal(dirs, e, o.Manager.LiveCount())
	}
}
func TestCanvasRuntimeStopPreservesSavedHumanFormatAndLiveEvents(t *testing.T) {
	f, s, o := actualCanvasRuntimeFixture(t)
	scene := actualFixtureScene(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sub := f.bus.Subscribe()
	defer sub.Close()
	type completed struct {
		r AssistResult
		e error
	}
	done := make(chan completed, 1)
	go func() {
		r, e := s.Scene(ctx, f.users["editor"], scene.ID, AssistReq{Prompt: "CANVAS_HANG edit private"})
		done <- completed{r, e}
	}()
	// Real900ms shared file polling must publish a draft before Stop.
	for {
		event, e := sub.Recv(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if v, ok := event.(events.CanvasUpdated); ok && strings.Contains(string(v.Doc), "native-1") {
			break
		}
	}
	patchCanvas(t, f.repoFixture, scene.ID, `{"format":"mermaid","source":"flowchart TD\n manual"}`)
	if stopping, e := s.Stop(ctx, f.users["editor"], scene.ID); e != nil || !stopping {
		t.Fatal(stopping, e)
	}
	dir := filepath.Join(o.DataDir, "canvas", scene.ID)
	if e := os.WriteFile(filepath.Join(dir, "release-fixture"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	select {
	case got := <-done:
		if got.e != nil || got.r.Mermaid == nil || *got.r.Mermaid != "flowchart TD\n manual" {
			t.Fatal(got)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	b, e := os.ReadFile(filepath.Join(dir, "canvas.mermaid"))
	if e != nil || string(b) != "flowchart TD\n manual" {
		t.Fatal(string(b), e)
	}
}
func TestCanvasRuntimeForeignResumeRefusedBeforeAnyPrivateAgent(t *testing.T) {
	f, s, o := actualCanvasRuntimeFixture(t)
	scene := actualFixtureScene(t, f)
	if _, e := f.store.Writer.Exec(`UPDATE sessions SET created_by=? WHERE id='session'`, f.users["viewer"].ID); e != nil {
		t.Fatal(e)
	}
	if e := f.repo.SetSession(context.Background(), scene.ID, "session"); e != nil {
		t.Fatal(e)
	}
	_, e := s.Scene(context.Background(), f.users["editor"], scene.ID, AssistReq{Prompt: "cannot resume foreign"})
	requireKind(t, e, core.Forbidden)
	row, e := f.repo.Get(context.Background(), scene.ID)
	if e != nil || row.SessionID == nil || *row.SessionID != "session" || o.Manager.LiveCount() != 0 {
		t.Fatal(row, e, o.Manager.LiveCount())
	}
}
