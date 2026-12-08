//go:build automation_goal_roles

package automation

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Root-only real private PTY fixtures. Synthetic replies are encoding/json
// generated (never manually escaped) and published through the source file
// envelope protocol; no installed provider or real user profile is queried.
func actualGoalRolesFixture(t *testing.T) (*GoalRoles, *GoalLoopsRepo, GoalLoop) {
	return actualGoalRolesProtocolFixture(t, false)
}
func actualGoalRolesProtocolFixture(t *testing.T, controller bool) (*GoalRoles, *GoalLoopsRepo, GoalLoop) {
	t.Helper()
	_, store := scheduledFixture(t)
	home, data, work, scratch := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("TMPDIR", t.TempDir())
	_, e := store.Writer.Exec(`INSERT INTO users(id,username,password_hash,created_at) VALUES('owner','private','none','2026-01-01T00:00:00Z')`)
	must(t, e)
	_, e = store.Writer.Exec(`UPDATE workspaces SET root_path=? WHERE id='ws'`, work)
	must(t, e)
	encoded, e := json.Marshal(map[string]string{"result": "Private role complete\nEvidence recorded."})
	must(t, e)
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	diag := filepath.Join(home, "private-goal-input.log")
	script := filepath.Join(t.TempDir(), "private-goal-agent")
	body := "#!/bin/sh\ndiag=" + quote(diag) + "\nreply=" + quote(string(encoded)) + "\n" + `
printf 'private goal ready\n'
esc=$(printf '\033')
hang=0
while IFS= read -r line; do
 printf 'READ <%s>\n' "$line" >> "$diag"
 case "$line" in *GOAL_PRIVATE_HANG*) hang=1 ;; esac
 case "$line" in
 *'then atomically rename it to '*'result.json'*)
  path=${line##*then atomically rename it to }
  path=${path%% *}
  path=${path%%"$esc"*}
  path=${path%.}
  printf 'PATH <%s>\n' "$path" >> "$diag"
  while [ "$hang" = 1 ]; do /bin/sleep 0.05; done
  printf '%s' "$reply" > "$path.tmp"
  /bin/mv "$path.tmp" "$path"
  printf 'private role published\n'
 ;;
 esac
done
`
	if controller {
		body = goalControllerPrivateScript(t, diag)
	}
	must(t, os.WriteFile(script, []byte(body), 0700))
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: script, Args: []string{"fresh", "{sid}"}}}, meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		if k == "PATH" {
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	bus, e := events.NewBus(128)
	must(t, e)
	manager := sessionmanager.New(sessionsrepo.New(store), bus, registry, sessionmanager.Options{Home: home, DataDir: data, Isolated: true})
	runs := agentrun.NewService(manager)
	providers, e := providerresolve.New(store, registry)
	must(t, e)
	repo := NewGoalLoopsRepo(store)
	loop, e := repo.Create(context.Background(), NewGoalLoop{WorkspaceID: "ws", Name: "private goal", RepoPath: work, CreatedBy: "owner", Definition: GoalLoopDefinition{Title: "private"}, Limits: DefaultGoalLoopLimits(), Config: DefaultGoalLoopConfig()})
	must(t, e)
	roles, e := NewGoalRoles(context.Background(), GoalRoleOptions{Goals: repo, Manager: manager, Runs: runs, Providers: providers, Workspaces: workspaces.New(store), Registry: NewGoalRegistry(), ProviderRegistry: registry, TempDir: scratch})
	must(t, e)
	t.Cleanup(func() {
		if t.Failed() {
			if b, e := os.ReadFile(diag); e == nil {
				if len(b) > 5000 {
					b = b[len(b)-5000:]
				}
				t.Logf("private goal fixture input tail %q", b)
			}
		}
		roles.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		must(t, runs.Close(ctx))
		_, e := manager.ShutdownAll(ctx)
		must(t, e)
		bus.Close()
	})
	return roles, repo, loop
}
func TestGoalRoleRuntimeActualResultPublicationHistoryAndDefinition(t *testing.T) {
	service, repo, loop := actualGoalRolesFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	iter, e := repo.AddIteration(ctx, loop.ID, loop.WorkspaceID, 1, "", loop.Config.Executors)
	must(t, e)
	role := loop.Config.Planner
	role.Provider = "fixture"
	got, e := service.Run(ctx, loop, iter.ID, "Planner", role, "inspect private fixture", loop.RepoPath, 8*time.Second)
	must(t, e)
	if got != "Private role complete\nEvidence recorded." {
		t.Fatal(got)
	}
	row, e := repo.GetIteration(ctx, loop.ID, 1)
	must(t, e)
	if len(row.Agents) != 2 || row.Agents[1].Status != "done" || row.Agents[1].SessionID == nil {
		t.Fatal(row.Agents)
	}
	session, e := service.o.Manager.Get(ctx, *row.Agents[1].SessionID)
	must(t, e)
	if session.Status != sessionmodel.Exited || service.o.Manager.IsLive(session.ID) {
		t.Fatal("managed role session not stopped", session)
	}
	ws, e := service.o.Workspaces.Get(ctx, loop.WorkspaceID)
	must(t, e)
	user, e := identity.New(repo.store).Get(ctx, loop.CreatedBy)
	must(t, e)
	definition, e := service.Define(ctx, ws, user, role, "inspect private definition", loop.RepoPath)
	must(t, e)
	if definition != got {
		t.Fatal(definition)
	}
	entries, e := os.ReadDir(service.o.TempDir)
	must(t, e)
	if len(entries) != 0 {
		t.Fatal("role scratch retained after joined completion", entries)
	}
}
func TestGoalRoleRuntimeCloseCancelsAndJoinsPublishedRole(t *testing.T) {
	service, repo, loop := actualGoalRolesFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	iter, e := repo.AddIteration(ctx, loop.ID, loop.WorkspaceID, 1, "", loop.Config.Executors)
	must(t, e)
	role := loop.Config.Planner
	role.Provider = "fixture"
	done := make(chan error, 1)
	go func() {
		_, e := service.Run(ctx, loop, iter.ID, "Planner", role, "GOAL_PRIVATE_HANG", loop.RepoPath, 10*time.Second)
		done <- e
	}()
	var sid string
	for sid == "" {
		row, e := repo.GetIteration(ctx, loop.ID, 1)
		must(t, e)
		if len(row.Agents) == 2 && row.Agents[1].SessionID != nil {
			sid = *row.Agents[1].SessionID
			break
		}
		select {
		case e := <-done:
			t.Fatal("role completed before publication", e)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	service.Close()
	if e := <-done; e == nil {
		t.Fatal("canceled role reported success")
	}
	row, e := repo.GetIteration(ctx, loop.ID, 1)
	must(t, e)
	if row.Agents[1].Status != "error" || service.o.Manager.IsLive(sid) {
		t.Fatal("accepted role survived Close", row.Agents)
	}
	entries, e := os.ReadDir(service.o.TempDir)
	must(t, e)
	if len(entries) != 0 {
		t.Fatal("canceled role scratch survived joined Close", entries)
	}
}
