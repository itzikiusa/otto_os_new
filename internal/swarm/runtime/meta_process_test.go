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
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/swarm"
	"otto/internal/swarm/control"
	"otto/internal/transcript"
	"otto/internal/workspaces"
)

// Root alone executes this generated private PTY provider; no installed agent,
// account, shell profile or inherited credentials participate.
func TestMetaTurnActualPrivatePTYTranscriptAndRetainedIdentity(t *testing.T) {
	if os.Getenv("OTTO_SWARM_TEST_PROCESS") != "1" {
		t.Skip("root-owned private PTY acceptance; set OTTO_SWARM_TEST_PROCESS=1")
	}
	o, _ := hostFixture(t)
	request := metaRequest(t, o)
	home, data := t.TempDir(), o.DataDir
	claude, codex := t.TempDir(), t.TempDir()
	pair := claude + ":" + codex
	t.Setenv(transcript.RootsEnvironment, pair)
	cwd, e := filepath.EvalSymlinks(request.CWD)
	if e != nil {
		t.Fatal(e)
	}
	project := filepath.Join(claude, transcript.EncodeCWD(cwd))
	if e = os.MkdirAll(project, 0700); e != nil {
		t.Fatal(e)
	}
	program := filepath.Join(t.TempDir(), "private-swarm-agent")
	body := `#!/bin/sh
path=$1
printf 'private swarm agent ready\n'
while IFS= read -r line; do
 case "$line" in *SWARM_PRIVATE_TURN*)
 printf '%s\n' '{"type":"user","message":{"role":"user","content":"private"}}' '{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"{\"tasks\":[]}"}]}}' >> "$path"
 printf 'private swarm published\n';;
 esac
done
`
	if e = os.WriteFile(program, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	t.Logf("private PTY test_pid=%d started_utc=%s HOME=%q DataDir=%q executable=%q", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano), home, data, program)
	absent := filepath.Join(home, "must-never-execute-other-provider")
	lookup := func(key string) (string, bool) {
		switch key {
		case "HOME", "USERPROFILE":
			return home, true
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
	args := []string{filepath.Join(project, "{sid}.jsonl")}
	overrides["claude"] = meta.ProviderOverride{Cmd: program, Args: args, ResumeArgs: args, ModelArgs: []string{}}
	registry := meta.NewRegistry(overrides, meta.Host{LookupEnv: lookup, ResolvesOnPath: func(path string) bool { return path == program && filepath.IsAbs(path) }})
	childEnv := [][2]string{}
	for _, entry := range os.Environ() {
		if key, _, ok := strings.Cut(entry, "="); ok {
			childEnv = append(childEnv, [2]string{key, ""})
		}
	}
	childEnv = append(childEnv, [2]string{"PATH", ""}, [2]string{"HOME", home}, [2]string{"USERPROFILE", home}, [2]string{"ZDOTDIR", home}, [2]string{"TMPDIR", home}, [2]string{transcript.RootsEnvironment, pair})
	manager := sessionmanager.New(sessionsrepo.New(o.Store), o.Events, registry, sessionmanager.Options{Home: home, DataDir: data, Isolated: true, IngestBase: "http://127.0.0.1:0", PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		return sessionmanager.Injection{Env: childEnv}, nil
	})})
	turns := agentrun.NewService(manager)
	o.Manager, o.Turns, o.Providers, o.Home, o.LookupEnv = manager, turns, registry, home, lookup
	// Service contains the old captured home only for tilde persistence; request
	// cwd here is already absolute and private. It borrows the same Store/control.
	h, e := NewHost(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if e := h.CloseContext(ctx); e != nil {
			t.Error(e)
			return
		}
		if e := turns.Close(ctx); e != nil {
			t.Error(e)
			return
		}
		if _, e := manager.ShutdownAll(ctx); e != nil {
			t.Error(e)
		}
	})
	subscription := o.Events.Subscribe()
	defer subscription.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	request.Prompt = "SWARM_PRIVATE_TURN"
	reply, id := h.RunSwarmAgent(ctx, request, control.Detached())
	if reply == nil || !swarm.PlanOK(*reply) || id == "" {
		t.Fatal("actual turn did not complete", reply, id)
	}
	run, e := o.Repository.GetRun(ctx, id)
	if e != nil || run.Status != "done" || run.SessionID == nil || run.FinishedAt == nil {
		t.Fatal(run, e)
	}
	session, e := manager.Get(ctx, *run.SessionID)
	if e != nil || session.ID != *run.SessionID || session.CreatedBy != request.User.ID {
		t.Fatal("retained source session identity", session, e)
	}
	if manager.LiveCount() != 1 {
		t.Fatal("successful meta turn did not retain actual PTY")
	}
	for {
		event, e := subscription.TryRecv()
		if e != nil {
			break
		}
		if update, ok := event.(events.SwarmRunUpdated); ok {
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(update.Run, &fields)
			if string(fields["result"]) != "null" {
				t.Fatal("nonrecruit result exposed in broadcast", string(update.Run))
			}
		}
	}
}
