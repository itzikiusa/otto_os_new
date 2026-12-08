//go:build runwithotto_runtime && (darwin || linux) && !otto_git_plugin_only

package runwithotto

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/issues"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Coordinator-only real PTY + private Git stage. The owned executable consumes
// the actual prompt, makes/commits the change and publishes the real reply-file
// protocol. It never invokes an installed/commercial agent or a stage callback.
func TestActualRunManagedExecutionCommitsAndRecordsOwnedSession(t *testing.T) {
	s, db, run, _ := runFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	home := t.TempDir()
	root := runGitRepo(t)
	runWrite(t, root, "app.txt", "base\n")
	runGit(t, root, "add", "app.txt")
	runGit(t, root, "commit", "-qm", "base")
	user, e := identity.New(db).Create(ctx, "managed-owner", "private-unused", "Owner", true)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Writer.Exec(`UPDATE workspaces SET root_path=? WHERE id='ws'`, root); e != nil {
		t.Fatal(e)
	}
	repo, e := s.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: "ws", Name: "managed", Path: root})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Writer.Exec(`UPDATE otto_runs SET created_by=?,repo_id=?,source_kind='channel',context_summary='Owned captured task',provider='fixture',goal='Change app and commit',mode='single_agent' WHERE id=?`, user.ID, repo.ID, run.ID); e != nil {
		t.Fatal(e)
	}
	script := filepath.Join(home, "private-run-agent")
	body := `#!/bin/sh
stty -icanon min 1 time 0
printf 'private run agent ready\n'
while IFS= read -r line; do
 case "$line" in
 *'OTTO FINAL REPLY:'*)
  target=${line#*then atomically rename it to }
  target=${target%% as your FINAL*}
  printf 'private managed change\n' > app.txt
  /usr/bin/git -c user.name=Private -c user.email=private@example.invalid add app.txt || exit 11
  /usr/bin/git -c user.name=Private -c user.email=private@example.invalid commit -qm 'owned managed change' || exit 12
  printf '{"reply":"Owned agent changed app.txt and committed the actual work."}' > "$target.tmp"
  /bin/mv "$target.tmp" "$target" || exit 13
  printf 'private final artifact published\n'
 ;;
 esac
done
`
	if e = os.WriteFile(script, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: script, Args: []string{}}}, meta.Host{LookupEnv: func(key string) (string, bool) {
		switch key {
		case "HOME":
			return home, true
		case "PATH":
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	manager := sessionmanager.New(sessionsrepo.New(db), bus, registry, sessionmanager.Options{Home: home, DataDir: t.TempDir()})
	turns := agentrun.NewService(manager)
	defer func() {
		cleanup, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		if e := turns.Close(cleanup); e != nil {
			t.Error(e)
		}
		if _, _, e := manager.ShutdownForRestart(cleanup); e != nil {
			t.Error(e)
		}
	}()
	clients := issues.NewClientPool()
	defer clients.CloseIdleConnections()
	sources, e := NewSources(SourcesOptions{Service: s, Clients: clients})
	if e != nil {
		t.Fatal(e)
	}
	r := &Runtime{o: RuntimeOptions{Service: s, Sources: sources, Turns: turns, Manager: manager}, users: identity.New(db), workspaces: workspaces.New(db)}
	run, e = s.repo.Get(ctx, run.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = r.stageResolve(ctx, run); e != nil {
		t.Fatal(e)
	}
	run, e = s.repo.Get(ctx, run.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = r.stageProvision(ctx, run); e != nil {
		t.Fatal(e)
	}
	run, e = s.repo.Get(ctx, run.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = r.stageExecute(ctx, run); e != nil {
		t.Fatal(e)
	}
	fresh, e := s.repo.Get(ctx, run.ID)
	if e != nil || fresh.ResultSummary == nil || *fresh.ResultSummary != "Owned agent changed app.txt and committed the actual work." || fresh.ContextSummary == nil || !strings.Contains(*fresh.ContextSummary, "Change app and commit") {
		t.Fatal(fresh, e)
	}
	if got := runGit(t, *fresh.WorktreePath, "log", "-1", "--format=%s"); got != "owned managed change" {
		t.Fatal(got)
	}
	if got := runGit(t, *fresh.WorktreePath, "status", "--porcelain"); got != "" {
		t.Fatal("agent did not commit actual work", got)
	}
	sessions, e := manager.ListLiveByMeta(ctx, "ws", nil, "run_id", run.ID)
	if e != nil || len(sessions) != 1 {
		t.Fatal(sessions, e)
	}
	var metadata map[string]any
	if e = json.Unmarshal(sessions[0].Meta, &metadata); e != nil || metadata["source"] != "run_with_otto" || metadata["cwd"] != *fresh.WorktreePath || metadata["run_id"] != run.ID {
		t.Fatal(metadata, e)
	}
	if e = manager.KillSession(ctx, sessions[0].ID); e != nil {
		t.Fatal(e)
	}
	if manager.IsLive(sessions[0].ID) {
		t.Fatal("owned stage agent retained")
	}
}
