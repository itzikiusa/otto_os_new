//go:build otto_product_private_agent && (darwin || linux)

package product

import (
	"context"
	"encoding/json"
	"fmt"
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
	"otto/internal/swarmrepo"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Root-only owned CLI protocol. The executable reads the actual source story
// and replayed history, derives its updated body from the received story title,
// and publishes the nested final chat artifact over the real managed PTY.
// No installed/commercial agent, callback runner or network is used.
func TestActualProductRefinementManagedProviderProtocol(t *testing.T) {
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
printf 'owned refinement provider ready\n'
seen=0
context_seen=0
source_title=
history_seen=0
while IFS= read -r line; do
 case "$line" in
 '# '*) source_title=${line#\# } ;;
 'Original contract') context_seen=1 ;;
 'PO: prior-00'|'PO: prior-01') exit 54 ;;
 'PO: prior-'*) history_seen=$((history_seen+1)) ;;
 'PO: keep the original contract') seen=$((seen+1)) ;;
 *'OTTO FINAL REPLY:'*)
  target=${line##*then atomically rename it to }
  target=${target%% as your FINAL action.*}
  [ "$seen" -eq 2 ] && [ "$history_seen" -eq 39 ] && [ "$context_seen" -eq 1 ] && [ -n "$source_title" ] || exit 51
  printf '%s%s%s' '{"reply":"{\"reply\":\"Contract clarified\",\"updated_story_md\":\"# ' "$source_title" ' retained\",\"summary\":\"Added precise AC\"}"}' > "$target.tmp" || exit 52
  /bin/mv "$target.tmp" "$target" || exit 53
  printf 'received full history and final reply protocol\n' >> .owned-refine-protocol.log
  printf 'owned refinement artifact published\n'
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

	story, e := repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Owned refinement contract", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "draft", Title: story.Title, BodyMD: "Original contract", CreatedBy: "owner"}); e != nil {
		t.Fatal(e)
	}
	resolver, e := providerresolve.New(db, registry)
	if e != nil {
		t.Fatal(e)
	}
	refine, e := NewRefinement(RefinementOptions{Runtime: runtime, Providers: resolver, Registry: registry, Swarm: swarmrepo.New(db), DataDir: data})
	if e != nil {
		t.Fatal(e)
	}
	user := identity.User{ID: "owner"}
	thread, e := refine.CreateThread(ctx, user, story.ID, CreateRefinementRequest{})
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if t.Failed() {
			if raw, e := os.ReadFile(filepath.Join(thread.CWD, ".owned-refine-protocol.log")); e == nil {
				t.Logf("actual refinement protocol %s", raw)
			}
		}
	}()
	for i := 0; i < 41; i++ {
		if _, e = repo.CreateRefinementMessage(ctx, productrepo.NewRefinementMessage{ThreadID: thread.ID, Role: "user", Body: fmt.Sprintf("prior-%02d", i)}); e != nil {
			t.Fatal(e)
		}
	}
	out, e := refine.SendMessage(ctx, user, thread.ID, SendRefinementRequest{Body: "keep the original contract", TurnID: ptr("actual-refine-turn"), Provider: ptr("fixture"), Model: ptr(" source-refine-model ")})
	if e != nil {
		t.Fatal(e)
	}
	if out.UserMessage.Body != "keep the original contract" || out.AgentMessage.Body != "Contract clarified" || !out.StoryUpdated || out.VersionNo == nil || *out.VersionNo != 2 {
		t.Fatal(out)
	}
	v, e := repo.LatestVersionOfKind(ctx, story.ID, "suggested")
	if e != nil || v == nil || v.Title != story.Title || v.BodyMD != "# "+story.Title+" retained" || v.ChangeNotes == nil || *v.ChangeNotes != "Added precise AC" {
		t.Fatal(v, e)
	}
	detail, e := refine.GetThread(ctx, user, thread.ID)
	if e != nil || len(detail.Messages) != 43 || detail.Messages[41].Role != "user" || detail.Messages[42].Role != "agent" {
		t.Fatal(detail, e)
	}
	if stopped, e := refine.StopTurn(ctx, user, thread.ID, "actual-refine-turn"); e != nil || stopped {
		t.Fatal("finished turn retained ownership", stopped, e)
	}
	var sid, rawMeta string
	if e = db.Reader.QueryRow(`SELECT id,meta_json FROM sessions WHERE workspace_id='ws'`).Scan(&sid, &rawMeta); e != nil {
		t.Fatal(e)
	}
	var metadata map[string]any
	if e = json.Unmarshal([]byte(rawMeta), &metadata); e != nil || metadata["source"] != "product_refine" || metadata["story_id"] != story.ID || metadata["thread_id"] != thread.ID || metadata["model"] != "source-refine-model" {
		t.Fatal(rawMeta, e)
	}
	if handle := manager.LiveHandle(sid); handle == nil || handle.HasExited() {
		t.Fatal("successful refinement session not openable")
	}
	protocol, e := os.ReadFile(filepath.Join(thread.CWD, ".owned-refine-protocol.log"))
	if e != nil || !strings.Contains(string(protocol), "received full history and final reply protocol") {
		t.Fatal(string(protocol), e)
	}
}
