package personalagents

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/agentrun"
	"otto/internal/meta"
	"otto/internal/personalagentsrepo"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
)

// The coordinator alone executes this opt-in fixture. Its sole provider is a
// generated private executable, with no inherited provider credentials or PATH.
func TestEngineActualPrivatePTYAtomicReportAndRetainedIdentity(t *testing.T) {
	if os.Getenv("OTTO_PERSONALAGENTS_TEST_PROCESS") != "1" {
		t.Skip("root-owned private provider PTY acceptance; set OTTO_PERSONALAGENTS_TEST_PROCESS=1")
	}
	engine, repo, store, agent, _ := engineFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	home := t.TempDir()
	program := filepath.Join(t.TempDir(), "private-personal-agent")
	t.Logf("actual private process fixture test_pid=%d started_utc=%s HOME=%q DataDir=%q executable=%q", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano), home, engine.o.DataDir, program)
	script := `#!/bin/sh
PATH=/usr/bin:/bin
export PATH
printf 'private personal agent ready\n'
while IFS= read -r line; do
 case "$line" in
  /*.report.md.tmp)
   final=${line%.tmp}
   printf '# Private report\n\nSUMMARY: private personal agent completed\n\nPrivate atomic result.\n' > "$line"
   mv "$line" "$final"
   printf 'private personal agent published\n';;
 esac
done
`
	if e := os.WriteFile(program, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	absent := filepath.Join(home, "never-execute-other-provider")
	overrides := map[string]meta.ProviderOverride{}
	for _, name := range []string{"codex", "agy", "shell"} {
		overrides[name] = meta.ProviderOverride{Cmd: absent, Args: []string{}, ResumeArgs: []string{}}
	}
	overrides["claude"] = meta.ProviderOverride{Cmd: program, Args: []string{}, ResumeArgs: []string{}, ModelArgs: []string{}}
	registry := meta.NewRegistry(overrides, meta.Host{LookupEnv: func(key string) (string, bool) {
		switch key {
		case "HOME", "USERPROFILE":
			return home, true
		case "SHELL":
			return absent, true
		case "PATH":
			return "", true
		}
		return "", false
	}, ResolvesOnPath: func(candidate string) bool { return candidate == program && filepath.IsAbs(candidate) }})
	manager := sessionmanager.New(sessionsrepo.New(store), engine.o.Events, registry, sessionmanager.Options{Home: home, DataDir: engine.o.DataDir, Isolated: true, IngestBase: "http://127.0.0.1:0", PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		return sessionmanager.Injection{Env: privateEngineChildEnv(home)}, nil
	})})
	turns := agentrun.NewService(manager)
	engine.o.Manager, engine.o.Turns = manager, turns
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if e := engine.Close(cleanup); e != nil {
			t.Error(e)
			return
		}
		if e := turns.Close(cleanup); e != nil {
			t.Error(e)
			return
		}
		if _, e := manager.ShutdownAll(cleanup); e != nil {
			t.Error(e)
		}
	})
	var e error
	agent, e = repo.Update(ctx, agent.ID, personalagentsrepo.PersonalAgentPatch{CWD: stringPointerForProcess(t.TempDir())})
	if e != nil {
		t.Fatal(e)
	}
	run, e := engine.Spawn(ctx, agent, nil, "manual")
	if e != nil {
		t.Fatal(e)
	}
	var finished personalagentsrepo.PersonalAgentRun
	for {
		finished, e = repo.GetRun(ctx, run.ID)
		if e != nil {
			t.Fatal(e)
		}
		if finished.Status != "running" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if finished.Status != "ok" || finished.SessionID == nil || finished.ReportPath == nil || finished.Error != nil {
		t.Fatal(finished)
	}
	if !strings.Contains(finished.Summary, "private personal agent completed") {
		t.Fatal("real report summary", finished)
	}
	path := *finished.ReportPath
	report, e := os.ReadFile(path)
	if e != nil || !strings.Contains(string(report), "Private atomic result.") {
		t.Fatal("persisted actual report", string(report), e)
	}
	retained, e := manager.Get(ctx, *finished.SessionID)
	if e != nil || retained.ID != *finished.SessionID {
		t.Fatal("captured identity", retained, e)
	}
	var n int
	if e := store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM personal_agent_runs WHERE id=? AND session_id=?", run.ID, retained.ID).Scan(&n); e != nil || n != 1 {
		t.Fatal("durable identity", n, e)
	}
	if e := engine.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if AgentInFlight(agent.ID) || CancelRun(run.ID) {
		t.Fatal("completed execution leaked ownership")
	}
}
func stringPointerForProcess(s string) *string { return &s }
