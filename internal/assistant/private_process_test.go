package assistant

import (
	"context"
	"os"
	"otto/internal/assistantrepo"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/sessiontranscript"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This gate is coordinator-owned actual process execution. Every program,
// transcript and HOME is a private fixture; no installed provider is resolved.
func TestThreadActualPrivatePTYNativeTranscriptAndCapturedStop(t *testing.T) {
	if os.Getenv("OTTO_ASSISTANT_TEST_PROCESS") != "1" {
		t.Skip("root-owned private provider PTY acceptance; set OTTO_ASSISTANT_TEST_PROCESS=1")
	}
	s, repo, store, owner, bus := threadsFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	home := t.TempDir()
	program := filepath.Join(t.TempDir(), "private-assistant-provider")
	script := `#!/bin/sh
PATH=/usr/bin:/bin
export PATH
sid="$1"
encoded=$(printf '%s' "$PWD" | sed 's/[^a-zA-Z0-9]/-/g')
root="$HOME/.claude/projects/$encoded"
mkdir -p "$root"
path="$root/$sid.jsonl"
printf 'private assistant ready\n'
count=0
while IFS= read -r line; do
 case "$line" in
  *HANG*) printf 'private assistant held\n'; continue;;
  *hello-private*)
   count=$((count+1))
   printf '{"type":"assistant","uuid":"private-%s","requestId":"private-%s","message":{"role":"assistant","model":"private-model","content":[{"type":"text","text":"private-reply-%s"}]}}\n' "$count" "$count" "$count" >> "$path"
   printf 'private assistant answered\n';;
 esac
done
`
	if e := os.WriteFile(program, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"claude": {Cmd: program, Args: []string{"{sid}"}, ResumeArgs: []string{"{sid}"}, ModelArgs: []string{}}}, meta.Host{LookupEnv: func(key string) (string, bool) {
		switch key {
		case "HOME":
			return home, true
		case "PATH":
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(candidate string) bool { return candidate == program && filepath.IsAbs(candidate) }})
	manager := sessionmanager.New(sessionsrepo.New(store), bus, registry, sessionmanager.Options{Home: home, DataDir: s.o.DataDir, Isolated: true, IngestBase: "http://127.0.0.1:0", PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		return sessionmanager.Injection{Env: privateThreadChildEnv(home)}, nil
	})})
	resolver, e := sessiontranscript.New(sessiontranscript.Options{Manager: manager, Sessions: sessionsrepo.New(store), Roots: transcript.RootsEnv{Explicit: filepath.Join(home, ".claude", "projects") + ":" + filepath.Join(home, ".codex", "sessions"), Isolated: true}})
	if e != nil {
		t.Fatal(e)
	}
	s.o.Manager = manager
	s.o.Transcripts = resolver
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if e := s.Close(cleanup); e != nil {
			t.Error(e)
			return
		}
		if _, e := manager.ShutdownAll(cleanup); e != nil {
			t.Error(e)
		}
	})
	if _, e := workspaces.New(store).EnsureScratch(ctx, home); e != nil {
		t.Fatal(e)
	}
	thread, e := repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Title: "Private native transcript", Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	started := time.Now()
	first, e := s.Send(ctx, owner, thread.ID, SendReq{Text: "hello-private"}, nil)
	if e != nil || first.Thread.Status != "working" {
		t.Fatal(first, e)
	}
	wait := func(label string, test func() bool) {
		t.Helper()
		for !test() {
			select {
			case <-ctx.Done():
				t.Fatal(label, ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	wait("real first turn settles", func() bool { return !IsInFlight(thread.ID) })
	if time.Since(started) < 8*time.Second {
		t.Fatal("source minimum turn timing was bypassed")
	}
	turns, e := repo.ListTurns(ctx, thread.ID, nil, 20)
	if e != nil || len(turns) != 2 || turns[1].Role != "assistant" || turns[1].Text != "private-reply-1" {
		t.Fatal("real native fold", turns, e)
	}
	thread, e = repo.GetThread(ctx, owner, thread.ID)
	if e != nil || thread.SessionID == nil {
		t.Fatal(thread, e)
	}
	sid := *thread.SessionID
	row, e := manager.Get(ctx, sid)
	if e != nil || row.ProviderSessionID == nil {
		t.Fatal("native session identity", row, e)
	}
	resolved, why := resolver.Resolve(ctx, row)
	if why != nil || !strings.HasSuffix(resolved.Path, *row.ProviderSessionID+".jsonl") {
		t.Fatal(resolved, why)
	}
	if !manager.IsLive(sid) {
		t.Fatal("quiet session should remain resumable/live")
	}
	_, e = s.Send(ctx, owner, thread.ID, SendReq{Text: "HANG-private"}, nil)
	if e != nil {
		t.Fatal(e)
	}
	wait("actual held resumed turn", func() bool { return manager.EngineTurnOpen(sid) })
	current := ExecutionID(thread.ID)
	if current == nil {
		t.Fatal("missing captured operation")
	}
	if e := StopExecution(ctx, thread.ID, *current); e != nil {
		t.Fatal(e)
	}
	if IsInFlight(thread.ID) || manager.IsLive(sid) {
		t.Fatal("stop did not join exact active PTY")
	}
	retained, e := manager.Get(ctx, sid)
	if e != nil || retained.ID != sid {
		t.Fatal("source stop must retain session for explicit handback", e)
	}
	if e := s.Close(ctx); e != nil {
		t.Fatal(e)
	}
}

func privateThreadChildEnv(home string) [][2]string {
	out := make([][2]string, 0, len(os.Environ())+5)
	for _, item := range os.Environ() {
		if key, _, ok := strings.Cut(item, "="); ok {
			out = append(out, [2]string{key, ""})
		}
	}
	return append(out, [2]string{"PATH", ""}, [2]string{"HOME", home}, [2]string{"USERPROFILE", home}, [2]string{"ZDOTDIR", home}, [2]string{"TMPDIR", home})
}
