//go:build otto_product_private_agent && (darwin || linux)

package product

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/issues"
	"otto/internal/meta"
	"otto/internal/productrepo"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Root-only actual owned provider protocol, not a fake runner/host callback. The
// executable reads the actual prompt/context, derives its output title from the
// context and publishes the instructed sibling/rename artifact over the real
// PTY path. It never runs an installed/commercial agent or contacts a network.
func TestActualProductRewriteManagedProviderProtocol(t *testing.T) {
	root := t.TempDir()
	home, data := filepath.Join(root, "home"), filepath.Join(root, "data")
	workspace := filepath.Join(home, "workspace")
	temp := filepath.Join(workspace, "temp")
	for _, p := range []string{home, data, temp} {
		if e := os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, e := state.Open(ctx, filepath.Join(data, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('owner','owner','x','Owner',0,'2026-01-01T00:00:00Z'); INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Product private protocol',?,'2026-01-01T00:00:00Z')`, workspace); e != nil {
		db.Close()
		t.Fatal(e)
	}
	script := filepath.Join(workspace, "owned-product-provider")
	body := `#!/bin/sh
stty -icanon min 1 time 0
printf 'owned product provider ready\n'
context_path=
while IFS= read -r line; do
 case "$line" in
 /*otto-product-rewrite-*-context.md)
  context_path=$line
  printf 'context received\n' >> .owned-product-protocol.log
 ;;
 *'Then atomically rename that file to '*)
  target=${line##*Then atomically rename that file to }
  target=${target%% as your LAST action.*}
  [ -n "$context_path" ] || exit 41
  /usr/bin/grep -q 'Original owned requirement: keep APIs.' "$context_path" || exit 42
  title=$(/usr/bin/sed -n '1s/^# //p' "$context_path")
  [ -n "$title" ] || exit 43
  printf 'actual context read; publishing sibling artifact\n'
  printf '{"title":"%s revised","body_markdown":"Owned requirement retained; APIs kept.","change_notes":"Context read by owned CLI"}' "$title" > "$target.tmp" || exit 44
  /bin/mv "$target.tmp" "$target" || exit 45
  printf 'published from received prompt\n' >> .owned-product-protocol.log
  printf 'owned product artifact published\n'
 ;;
 esac
done
`
	if e = os.WriteFile(script, []byte(body), 0700); e != nil {
		db.Close()
		t.Fatal(e)
	}
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: script, Args: []string{}}}, meta.Host{LookupEnv: func(k string) (string, bool) {
		switch k {
		case "HOME":
			return home, true
		case "PATH":
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	bus, e := events.NewBus(128)
	if e != nil {
		db.Close()
		t.Fatal(e)
	}
	manager := sessionmanager.New(sessionsrepo.New(db), bus, registry, sessionmanager.Options{Home: home, DataDir: data})
	turns := agentrun.NewService(manager)
	repo := productrepo.New(db)
	service, e := NewService(repo, issues.NewRepository(db), secrets.NewFileStore(filepath.Join(root, "secrets")))
	if e != nil {
		t.Fatal(e)
	}
	host, e := NewAgentHost(AgentHostOptions{Store: db, Repository: repo, Manager: manager, Turns: turns, Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	runtime, e := NewRuntime(RuntimeOptions{Service: service, Host: host, Library: contextengine.NewLibrary(filepath.Join(root, "context-library")), Home: home, TempDir: temp})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		// Ownership is retained until joined; no deadline followed by freeing the DB.
		if e := runtime.Close(context.Background()); e != nil {
			t.Error("runtime cleanup", e)
			return
		}
		if e := turns.Close(context.Background()); e != nil {
			t.Error("turn cleanup", e)
			return
		}
		if _, e := manager.ShutdownAll(context.Background()); e != nil {
			t.Error("manager cleanup", e)
			return
		}
		bus.Close()
		if e := db.Close(); e != nil {
			t.Error(e)
		}
	})
	// Diagnostics run before Cleanup, while actual session screens/files exist.
	defer func() {
		if !t.Failed() {
			return
		}
		rows, e := db.Reader.Query("SELECT id,provider,status FROM sessions")
		if e == nil {
			defer rows.Close()
			for rows.Next() {
				var id, provider, status string
				if rows.Scan(&id, &provider, &status) == nil {
					t.Logf("owned session %s provider=%s status=%s screen=%+v", id, provider, status, manager.CaptureScreen(id))
				}
			}
		}
		if raw, e := os.ReadFile(filepath.Join(workspace, ".owned-product-protocol.log")); e == nil {
			t.Logf("owned CLI protocol log: %s", raw)
		}
		files, _ := filepath.Glob(filepath.Join(temp, "otto-product-rewrite-*"))
		for _, path := range files {
			if raw, e := os.ReadFile(path); e == nil {
				t.Logf("owned diagnostic %s: %s", filepath.Base(path), raw)
			}
		}
	}()
	story, e := repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Owned actual Product story", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "draft", Title: story.Title, BodyMD: "Original owned requirement: keep APIs.", CreatedBy: "owner"}); e != nil {
		t.Fatal(e)
	}
	sub := bus.Subscribe()
	defer sub.Close()
	if e = runtime.RunRewrite(ctx, RewriteRequest{Workspace: workspaces.Workspace{ID: "ws", RootPath: workspace}, UserID: "owner", StoryID: story.ID, Provider: "fixture", Model: ptr("source-model-attribution"), CWD: workspace}); e != nil {
		t.Fatal(e)
	}
	version, e := repo.LatestVersionOfKind(ctx, story.ID, "suggested")
	if e != nil || version == nil {
		t.Fatalf("actual suggested version absent: %#+v %v", version, e)
	}
	if version.Title != "Owned actual Product story revised" || version.BodyMD != "Owned requirement retained; APIs kept." || version.ChangeNotes == nil || *version.ChangeNotes != "Context read by owned CLI" || version.CreatedBy != "owner" {
		t.Fatalf("actual provider version %#+v", version)
	}
	current, e := repo.GetStory(ctx, story.ID)
	if e != nil || current.Stage != "refined" || current.Title != story.Title {
		t.Fatalf("actual source stage/title %#+v %v", current, e)
	}
	history, e := repo.ListEvents(ctx, story.ID, ptr("rewrite"))
	if e != nil || len(history) != 1 || history[0].Kind != "rewrite_suggested" {
		t.Fatalf("actual history %#+v %v", history, e)
	}
	event, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	for {
		if p, ok := event.(events.ProductChanged); ok {
			if p.StoryID != story.ID || p.Section != "rewrite" || p.Status != "done" {
				t.Fatal(p)
			}
			break
		}
		event, e = sub.TryRecv()
		if e != nil {
			t.Fatal("actual ProductChanged missing", e)
		}
	}
	var sid string
	var rawMeta string
	if e = db.Reader.QueryRow("SELECT id,meta_json FROM sessions WHERE workspace_id='ws'").Scan(&sid, &rawMeta); e != nil {
		t.Fatal(e)
	}
	if handle := manager.LiveHandle(sid); handle == nil || handle.HasExited() {
		t.Fatal("successful source session must stay openable")
	}
	var attrs map[string]any
	if e = json.Unmarshal([]byte(rawMeta), &attrs); e != nil {
		t.Fatal(e)
	}
	work, ok := attrs["work"].(map[string]any)
	if !ok || work["story_id"] != story.ID || attrs["source"] != "product-analysis" || attrs["model"] != "source-model-attribution" {
		t.Fatalf("actual source attribution %s", rawMeta)
	}
	protocol, e := os.ReadFile(filepath.Join(workspace, ".owned-product-protocol.log"))
	if e != nil || !strings.Contains(string(protocol), "context received") || !strings.Contains(string(protocol), "published from received prompt") {
		t.Fatalf("actual provider did not consume instructions %s %v", protocol, e)
	}
	if host.AgentCancels().IsLivePrefix("story:" + story.ID + ":") {
		t.Fatal("finished actual run orphaned cancellation registration")
	}
}
