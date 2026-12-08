//go:build !otto_git_plugin_only

package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/agentrun"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"otto/internal/transcript"
	"otto/internal/workspaces"
)

// This opt-in fixture executes only its generated private provider. Root owns
// execution, including PTY/child cleanup and isolated environment receipts.
func TestTaskTurnActualPrivatePTYReusesIdentityAndRejectsOldTranscript(t *testing.T) {
	if os.Getenv("OTTO_SWARM_TEST_PROCESS") != "1" {
		t.Skip("root-owned private PTY acceptance; set OTTO_SWARM_TEST_PROCESS=1")
	}
	o, _ := hostFixture(t)
	request := metaRequest(t, o)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cwd, e := filepath.EvalSymlinks(request.CWD)
	if e != nil {
		t.Fatal(e)
	}
	root, codex := t.TempDir(), t.TempDir()
	pair := root + ":" + codex
	t.Setenv(transcript.RootsEnvironment, pair)
	projectDir := filepath.Join(root, transcript.EncodeCWD(cwd))
	if e = os.MkdirAll(projectDir, 0700); e != nil {
		t.Fatal(e)
	}
	barrier := filepath.Join(t.TempDir(), "release-second")
	program := filepath.Join(t.TempDir(), "private-task-provider")
	body := `#!/bin/sh
path=$1
barrier=$2
printf 'private task ready\n'
while IFS= read -r line; do
 case "$line" in
 'TASK: PRIVATE_FIRST')
 printf '%s\n' '{"type":"user","message":{"role":"user","content":"PRIVATE_FIRST"}}' '{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"{\"status\":\"done\",\"summary\":\"first-result\"}"}]}}' >> "$path"
 printf 'first complete\n';;
 'TASK: PRIVATE_SECOND')
 printf '%s\n' '{"type":"user","message":{"role":"user","content":"PRIVATE_SECOND"}}' >> "$path"
 printf 'second entered\n'
 while [ ! -f "$barrier" ]; do /bin/sleep 0.02; done
 printf '%s\n' '{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"{\"status\":\"done\",\"summary\":\"second-result\"}"}]}}' >> "$path"
 printf 'second complete\n';;
 esac
done
`
	if e = os.WriteFile(program, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	t.Logf("private task PTY test_pid=%d started_utc=%s HOME=%q DataDir=%q executable=%q barrier=%q", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano), o.Home, o.DataDir, program, barrier)
	absent := filepath.Join(o.Home, "absent-other-provider")
	lookup := func(key string) (string, bool) {
		switch key {
		case "HOME", "USERPROFILE":
			return o.Home, true
		case "PATH":
			return "", true
		case "SHELL":
			return absent, true
		case transcript.RootsEnvironment:
			return pair, true
		default:
			return "", false
		}
	}
	overrides := map[string]meta.ProviderOverride{}
	for _, name := range []string{"codex", "agy", "shell"} {
		overrides[name] = meta.ProviderOverride{Cmd: absent, Args: []string{}, ResumeArgs: []string{}}
	}
	args := []string{filepath.Join(projectDir, "{sid}.jsonl"), barrier}
	overrides["claude"] = meta.ProviderOverride{Cmd: program, Args: args, ResumeArgs: args, ModelArgs: []string{}}
	registry := meta.NewRegistry(overrides, meta.Host{LookupEnv: lookup, ResolvesOnPath: func(path string) bool { return path == program && filepath.IsAbs(path) }})
	environment := [][2]string{}
	for _, entry := range os.Environ() {
		if key, _, ok := strings.Cut(entry, "="); ok {
			environment = append(environment, [2]string{key, ""})
		}
	}
	environment = append(environment, [2]string{"HOME", o.Home}, [2]string{"USERPROFILE", o.Home}, [2]string{"PATH", ""}, [2]string{"ZDOTDIR", o.Home}, [2]string{"TMPDIR", o.TempDir}, [2]string{transcript.RootsEnvironment, pair})
	manager := sessionmanager.New(sessionsrepo.New(o.Store), o.Events, registry, sessionmanager.Options{Home: o.Home, DataDir: o.DataDir, Isolated: true, IngestBase: "http://127.0.0.1:0", PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		return sessionmanager.Injection{Env: environment}, nil
	})})
	turns := agentrun.NewService(manager)
	o.Manager, o.Turns, o.Providers, o.LookupEnv = manager, turns, registry, lookup
	o.GitOptions.GitBinary = filepath.Join(o.Home, "absent-private-git")
	o.GitOptions.Environment = []string{"PATH=", "HOME=" + o.Home}
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if e := h.CloseContext(cleanup); e != nil {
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
	project, e := o.Repository.CreateProject(ctx, swarmrepo.NewProject{SwarmID: request.SwarmID, WorkspaceID: request.Workspace.ID, Name: "private-task", RepoPath: &cwd, CreatedBy: request.User.ID})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Repository.UpdateAgent(ctx, request.AgentID, swarmrepo.AgentPatch{CWDMode: valuePointer(valuePointer("repo"))}); e != nil {
		t.Fatal(e)
	}
	makeRun := func(title string) swarmrepo.SwarmRun {
		t.Helper()
		task, e := o.Repository.CreateTask(ctx, swarmrepo.NewTask{ProjectID: project.ID, SwarmID: request.SwarmID, WorkspaceID: request.Workspace.ID, Title: title, CreatedBy: request.User.ID, Labels: json.RawMessage(`[]`), DependsOn: json.RawMessage(`[]`)})
		if e != nil {
			t.Fatal(e)
		}
		run, e := o.Repository.CreateRun(ctx, swarmrepo.NewRun{WorkspaceID: request.Workspace.ID, SwarmID: request.SwarmID, AgentID: request.AgentID, ProjectID: &project.ID, TaskID: &task.ID, Kind: "task", Trigger: "manual"})
		if e != nil {
			t.Fatal(e)
		}
		return run
	}
	first := makeRun("PRIVATE_FIRST")
	if result := h.RunTurn(ctx, first); result == nil || result.Summary != "first-result" {
		// Read only this fixture's known private rows and paths. Keep these
		// diagnostics before Cleanup retires the owned PTY and temporary files.
		diagnosticCtx, diagnosticCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer diagnosticCancel()
		persisted, readErr := o.Repository.GetRun(diagnosticCtx, first.ID)
		runJSON, marshalErr := json.Marshal(persisted)
		t.Logf("first task predicate: result=%+v run_id=%q task_id=%v agent_id=%q project_id=%q ctx_err=%v live_count=%d persisted_run=%s read_err=%v marshal_err=%v", result, first.ID, first.TaskID, request.AgentID, project.ID, ctx.Err(), manager.LiveCount(), runJSON, readErr, marshalErr)
		if readErr == nil && persisted.SessionID != nil {
			row, sessionErr := manager.Get(diagnosticCtx, *persisted.SessionID)
			rowJSON, rowMarshalErr := json.Marshal(row)
			t.Logf("first task session: session_id=%q row=%s read_err=%v marshal_err=%v", *persisted.SessionID, rowJSON, sessionErr, rowMarshalErr)
		}
		entries, listErr := os.ReadDir(projectDir)
		t.Logf("first task private transcript directory=%q list_err=%v", projectDir, listErr)
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".jsonl") || !entry.Type().IsRegular() {
				continue
			}
			path := filepath.Join(projectDir, entry.Name())
			raw, readErr := os.ReadFile(path)
			t.Logf("first task private transcript path=%q bytes=%d raw=%q read_err=%v", path, len(raw), raw, readErr)
		}
		t.Fatal(result)
	}
	first, e = o.Repository.GetRun(ctx, first.ID)
	if e != nil || first.Status != "done" || first.SessionID == nil {
		t.Fatal(first, e)
	}
	session, e := manager.Get(ctx, *first.SessionID)
	if e != nil || session.CreatedBy != request.User.ID || session.ProviderSessionID == nil || manager.LiveCount() != 1 {
		t.Fatal(session, e)
	}
	second := makeRun("PRIVATE_SECOND")
	done := make(chan *swarm.SwarmTurnResult, 1)
	go func() { done <- h.RunTurn(ctx, second) }()
	// Always release and join on assertion failure, before borrowed owners close.
	joined := false
	defer func() {
		_ = os.WriteFile(barrier, []byte("release"), 0600)
		if !joined {
			cancel()
			<-done
		}
	}()
	path := filepath.Join(projectDir, *session.ProviderSessionID+".jsonl")
	for {
		raw, _ := os.ReadFile(path)
		if strings.Contains(string(raw), `"content":"PRIVATE_SECOND"`) {
			break
		}
		select {
		case premature := <-done:
			joined = true
			t.Fatal("second turn completed before its own reply", premature)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	select {
	case premature := <-done:
		joined = true
		t.Fatal("old completed transcript adopted", premature)
	case <-time.After(150 * time.Millisecond):
	}
	if e = os.WriteFile(barrier, []byte("release"), 0600); e != nil {
		t.Fatal(e)
	}
	select {
	case result := <-done:
		joined = true
		if result == nil || result.Summary != "second-result" {
			t.Fatal(result)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	second, e = o.Repository.GetRun(ctx, second.ID)
	if e != nil || second.Status != "done" || second.SessionID == nil || *second.SessionID != *first.SessionID || manager.LiveCount() != 1 {
		t.Fatal("original session identity not retained", first, second, e)
	}
	current, e := manager.Get(ctx, *first.SessionID)
	if e != nil || current.CreatedBy != request.User.ID {
		t.Fatal(current, e)
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(current.Meta, &fields)
	if string(fields["run_id"]) != `"`+second.ID+`"` {
		t.Fatal("reused session kept stale work attribution", string(current.Meta))
	}
	for _, run := range []swarmrepo.SwarmRun{first, second} {
		if _, e = os.Stat(h.taskOutPath(run.ID)); !os.IsNotExist(e) {
			t.Fatal("result file leak", e)
		}
		if h.runCancels.IsLive(run.ID) {
			t.Fatal("cancel registration leak")
		}
	}
}

// This diagnoses the real constructor boundary without entering a native child:
// hostFixture's final PreSpawn panic remains armed for every provider.
func TestTaskProjectSessionRequiresActualContextResolverBeforeSpawn(t *testing.T) {
	o, _ := hostFixture(t)
	req := metaRequest(t, o)
	ctx := context.Background()
	project, e := o.Repository.CreateProject(ctx, swarmrepo.NewProject{SwarmID: req.SwarmID, WorkspaceID: req.Workspace.ID, Name: "private-context-diagnostic", CreatedBy: req.User.ID})
	if e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(map[string]any{"source": "swarm", "swarm_id": req.SwarmID, "agent_id": req.AgentID, "project_id": project.ID})
	if e != nil {
		t.Fatal(e)
	}
	// Preserve the original missing-dependency reproduction as an explicit
	// incomplete custom validator configuration. Default New now uses the real
	// common Projects resolver, tested separately through actual SQL writes.
	diagnosticManager := sessionmanager.New(sessionsrepo.New(o.Store, sessionsrepo.Validators{}), o.Events, o.Providers, sessionmanager.Options{Home: o.Home, DataDir: o.DataDir, Isolated: true, PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		panic("missing-resolver diagnostic reached native boundary")
	})})
	_, e = diagnosticManager.Create(ctx, req.Workspace, req.User.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &req.Provider, CWD: &req.CWD, Title: &req.Title, Meta: raw}, nil)
	if e == nil || e.Error() != "internal: session project context resolver is not configured" {
		t.Fatalf("underlying real Create error=%v", e)
	}
	if diagnosticManager.LiveCount() != 0 {
		t.Fatal("diagnostic unexpectedly started a child")
	}
	t.Logf("underlying real Manager.Create error (no native boundary): %v", e)
}
