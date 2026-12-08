//go:build otto_product_private_agent && (darwin || linux)

package product

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/agentrun"
	"otto/internal/canvas"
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
)

// Root-only actual managed protocol, deliberately exercising the source lazy
// fallback under the SAME actual manager DataDir. Its initial expected failure
// must establish the source protected-data admission bug before any adaptation.
func TestActualProductDiscoveryManagedFallbackProtocol(t *testing.T) {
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
	if _, e = db.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('owner','owner','x','Owner',0,'2026-01-01T00:00:00Z'); INSERT INTO workspaces(id,name,root_path,created_at)VALUES('ws','Private discovery',?,'2026-01-01T00:00:00Z'); INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('ws','owner','editor')`, workspace); e != nil {
		db.Close()
		t.Fatal(e)
	}
	script := filepath.Join(workspace, "owned-discovery-provider")
	body := `#!/bin/sh
umask 077
: > .owned-discovery-protocol.log
phase() { printf '%s\n' "$1" >> .owned-discovery-protocol.log; }
trap 'code=$?; printf "exit=%s\n" "$code" >> .owned-discovery-protocol.log' EXIT
phase provider-start
stty -icanon min 1 time 0
phase terminal-configured
printf 'owned discovery provider ready\n'
sentinel=0
context_seen=0
message_seen=0
paste_start=$(printf '\033[200~')
paste_end=$(printf '\033[201~')
while IFS= read -r line; do
 case "$line" in "$paste_start"*) line=${line#"$paste_start"}; phase paste-start-decoded ;; esac
 case "$line" in *"$paste_end") line=${line%"$paste_end"}; phase paste-end-decoded ;; esac
 case "$line" in
 *'OTTO_TASK: discovery_chat'*) phase sentinel-substring ;;
 esac
 case "$line" in
 'OTTO_TASK: discovery_chat') sentinel=1; phase sentinel-exact ;;
 'Original discovery contract') context_seen=1; phase context-exact ;;
 'User: legacy-message-must-not-replay') phase forbidden-history; exit 54 ;;
 'User: research scope') message_seen=1; phase message-exact ;;
 *'OTTO FINAL REPLY:'*)
  phase final-instruction
  printf 'flags=%s,%s,%s\n' "$sentinel" "$context_seen" "$message_seen" >> .owned-discovery-protocol.log
  target=${line##*then atomically rename it to }
  target=${target%% as your FINAL action.*}
  case "$target" in "$PWD"/*) phase target-in-cwd ;; *) phase target-outside-cwd ;; esac
  [ "$sentinel" -eq 1 ] && [ "$context_seen" -eq 1 ] && [ "$message_seen" -eq 1 ] || exit 51
  printf '%s' '{"reply":"Discovery reply\n\n` + "```json" + `\n{\"actions\":[{\"type\":\"add_notes\",\"notes\":[{\"body\":\"Explicit approval remains required\"}]}]}\n` + "```" + `"}' > "$target.tmp" || exit 52
  phase temporary-reply-written
  /bin/mv "$target.tmp" "$target" || exit 53
  phase reply-renamed
  printf 'actual discovery prompt and final reply artifact\n' >> .owned-discovery-protocol.log
  printf 'owned discovery artifact published\n'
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
	runtime, e := NewRuntime(RuntimeOptions{Service: service, Host: host, Library: contextengine.NewLibrary(filepath.Join(root, "library")), Home: home, TempDir: temp})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := runtime.Close(context.Background()); e != nil {
			t.Error(e)
			return
		}
		if e := turns.Close(context.Background()); e != nil {
			t.Error(e)
			return
		}
		if _, e := manager.ShutdownAll(context.Background()); e != nil {
			t.Error(e)
			return
		}
		bus.Close()
		if e := db.Close(); e != nil {
			t.Error(e)
		}
	})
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
	}()
	story, e := repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Owned discovery contract", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "draft", Title: story.Title, BodyMD: "Original discovery contract", CreatedBy: "owner"}); e != nil {
		t.Fatal(e)
	}
	resolver, e := providerresolve.New(db, registry)
	if e != nil {
		t.Fatal(e)
	}
	discovery, e := NewDiscoveryChat(DiscoveryChatOptions{Runtime: runtime, Providers: resolver, Registry: registry, Canvas: canvas.NewRepo(db), DataDir: data})
	if e != nil {
		t.Fatal(e)
	}
	user := identity.User{ID: "owner"}
	chat, e := discovery.CreateChat(ctx, user, story.ID, CreateDiscoveryChatRequest{})
	if e != nil {
		t.Fatal(e)
	}
	if !strings.HasPrefix(chat.CWD, data+"/product/discovery-chat/") {
		t.Fatal("actual generated source fallback missing", chat)
	}
	if _, e = os.Stat(chat.CWD); !os.IsNotExist(e) {
		t.Fatal("source fallback must remain lazy until turn", e)
	}
	defer func() {
		if t.Failed() {
			if raw, e := os.ReadFile(filepath.Join(chat.CWD, ".owned-discovery-protocol.log")); e == nil {
				t.Logf("owned discovery protocol %s", raw)
			}
		}
	}()
	if _, e = repo.AddDiscoveryChatMessage(ctx, productrepo.NewDiscoveryChatMessage{ChatID: chat.ID, Role: "user", Body: "legacy-message-must-not-replay"}); e != nil {
		t.Fatal(e)
	}
	out, e := discovery.SendMessage(ctx, user, chat.ID, SendDiscoveryChatRequest{Body: "research scope", Provider: ptr("fixture"), TurnID: ptr("actual-discovery-turn"), Model: ptr(" source-discovery-model ")})
	if e != nil {
		t.Fatal(e)
	}
	if out.UserMessage.Body != "research scope" || out.AgentMessage.Body != "Discovery reply" || out.AgentMessage.ActionsJSON == nil || !strings.Contains(*out.AgentMessage.ActionsJSON, "Explicit approval remains required") {
		t.Fatal(out)
	}
	detail, e := discovery.GetChat(ctx, user, chat.ID)
	if e != nil || detail.Chat.SessionID == nil || len(detail.Messages) != 3 {
		t.Fatal(detail, e)
	}
	notes, e := repo.ListNotes(ctx, story.ID)
	if e != nil || len(notes) != 0 {
		t.Fatal("proposed action auto-applied", notes, e)
	}
	if stopped, e := discovery.StopTurn(ctx, user, chat.ID, "actual-discovery-turn"); e != nil || stopped {
		t.Fatal("finished turn ownership retained", stopped, e)
	}
}
