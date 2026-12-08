//go:build otto_product_private_agent && (darwin || linux)

package product

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/issues"
	"otto/internal/meta"
	"otto/internal/productrepo"
	"otto/internal/providerresolve"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"path/filepath"
	"testing"
	"time"
)

// Root-only real managed PTY: source mockup prompt drives actual file edits
// and final chat artifacts; the second call must resume that exact session.
// No installed/commercial agent, callback runner or network is used.
func TestActualProductMockupManagedFileEditAndSessionResume(t *testing.T) {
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
	if _, e = db.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('ws','owner','editor')`); e != nil {
		t.Fatal(e)
	}
	script := filepath.Join(workspace, "owned-product-provider")
	body := `#!/bin/sh
stty -icanon min 1 time 0
printf 'owned mockup provider ready\n'
escape=$(printf '\033')
paste_begin="${escape}[200~"
paste_end="${escape}[201~"
turn=0
sentinel=0
request=0
while IFS= read -r line; do
 # Decode only the exact PTY bracketed-paste transport boundaries.
 case "$line" in "$paste_begin"*) line=${line#"$paste_begin"} ;; esac
 case "$line" in *"$paste_end") line=${line%"$paste_end"} ;; esac
 case "$line" in
 'OTTO_TASK: mockup_assist') sentinel=1 ;;
 'Request: owned create'|'Request: owned refine') request=1 ;;
 *'OTTO FINAL REPLY:'*)
  target=${line##*then atomically rename it to }
  target=${target%% as your FINAL action.*}
  [ "$sentinel" -eq 1 ] && [ "$request" -eq 1 ] || exit 51
  turn=$((turn+1))
  printf '<p>owned turn %s</p>\n' "$turn" > design.html || exit 52
  printf '%s' '{"reply":"Mockup edited"}' > "$target.tmp" || exit 53
  /bin/mv "$target.tmp" "$target" || exit 54
  printf 'owned source-file turn %s complete\n' "$turn" >> .owned-product-protocol.log
  sentinel=0
  request=0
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
		files, _ := filepath.Glob(filepath.Join(temp, "otto-product-*"))
		for _, path := range files {
			if raw, e := os.ReadFile(path); e == nil {
				t.Logf("owned diagnostic %s: %s", filepath.Base(path), raw)
			}
		}
	}()

	story, e := repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Owned mockup contract", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	media, e := NewMediaService(MediaOptions{Store: db, Repository: repo, Events: bus, DataDir: data})
	if e != nil {
		t.Fatal(e)
	}
	resolver, e := providerresolve.New(db, registry)
	if e != nil {
		t.Fatal(e)
	}
	assist, e := NewMockupAssist(MockupAssistOptions{Runtime: runtime, Media: media, Providers: resolver, Registry: registry})
	if e != nil {
		t.Fatal(e)
	}
	user := identity.User{ID: "owner"}
	first, e := assist.Assist(ctx, user, story.ID, MockupAssistRequest{Prompt: "owned create", Provider: ptr("fixture"), Model: ptr(" owned-model ")})
	if e != nil {
		t.Fatal("actual source-generated scratch admission/turn", e)
	}
	b, e := media.Read(ctx, first)
	if e != nil || string(b) != "<p>owned turn 1</p>\n" {
		t.Fatal(string(b), e)
	}
	var initialMeta map[string]any
	if first.MetaJSON == nil {
		t.Fatal("missing metadata")
	}
	if e = json.Unmarshal([]byte(*first.MetaJSON), &initialMeta); e != nil {
		t.Fatal(e)
	}
	session, ok := initialMeta["assist_session_id"].(string)
	if !ok || session == "" {
		t.Fatal(initialMeta)
	}
	second, e := assist.Assist(ctx, user, story.ID, MockupAssistRequest{Prompt: "owned refine", MockupID: &first.ID, Format: ptr("weird"), Provider: ptr("fixture")})
	if e != nil {
		t.Fatal(e)
	}
	b, e = media.Read(ctx, second)
	if e != nil || string(b) != "<p>owned turn 2</p>\n" || second.ID != first.ID || second.StoragePath == first.StoragePath {
		t.Fatal(second, string(b), e)
	}
	var secondMeta map[string]any
	if e = json.Unmarshal([]byte(*second.MetaJSON), &secondMeta); e != nil || secondMeta["assist_session_id"] != session || secondMeta["format"] != "html" || secondMeta["group"] != "Screens" {
		t.Fatal(secondMeta, e)
	}
	var count int
	if e = db.Reader.QueryRow(`SELECT count(*) FROM sessions WHERE workspace_id='ws'`).Scan(&count); e != nil || count != 1 {
		t.Fatal("session not resumed", count, e)
	}
	var rawMeta string
	if e = db.Reader.QueryRow(`SELECT meta_json FROM sessions WHERE id=?`, session).Scan(&rawMeta); e != nil {
		t.Fatal(e)
	}
	var metadata map[string]any
	if e = json.Unmarshal([]byte(rawMeta), &metadata); e != nil || metadata["source"] != "mockup_assist" || metadata["story_id"] != story.ID || metadata["attachment_id"] != first.ID || metadata["model"] != "owned-model" {
		t.Fatal(rawMeta, e)
	}
	if live := manager.LiveHandle(session); live == nil || live.HasExited() {
		t.Fatal("successful mockup session is not openable")
	}
	if c, e := claimMockup(first.ID); e != nil {
		t.Fatal("settled claim retained", e)
	} else {
		c.Close()
	}
}
