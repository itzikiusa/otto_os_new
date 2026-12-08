//go:build (darwin || linux) && cgo

package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"otto/internal/core"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// This executable is a private PTY fixture only, never a production reply path.
func TestPrivateClaudePTYFixture(t *testing.T) {
	if os.Getenv("OTTO_ORCH_FIXTURE") != "1" {
		return
	}
	raw := exec.Command("/bin/stty", "raw", "-echo")
	raw.Stdin = os.Stdin
	raw.Stdout = os.Stdout
	raw.Stderr = os.Stderr
	if err := raw.Run(); err != nil {
		os.Exit(71)
	}
	sid := ""
	for i, arg := range os.Args {
		if arg == "--session-id" && i+1 < len(os.Args) {
			sid = os.Args[i+1]
		}
	}
	root := os.Getenv("OTTO_ORCH_ROOT")
	cwd, _ := os.Getwd()
	dir := filepath.Join(root, transcript.EncodeCWD(cwd))
	_ = os.MkdirAll(dir, 0700)
	f, err := os.OpenFile(filepath.Join(root, "attempts"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		os.Exit(72)
	}
	fmt.Fprintf(f, "%d %s\n", os.Getpid(), sid)
	_ = f.Close()
	mode := os.Getenv("OTTO_ORCH_MODE")
	if mode != "silent" {
		fmt.Print("ready\n")
	}
	if mode == "startup" {
		select {}
	}
	if mode == "slow-read" {
		time.Sleep(250 * time.Millisecond)
	}
	if mode == "blocked-read" {
		time.Sleep(5 * time.Second)
	}
	var prompt []byte
	one := make([]byte, 1)
	for {
		n, e := os.Stdin.Read(one)
		if e != nil {
			os.Exit(73)
		}
		if n > 0 {
			if one[0] == '\r' {
				break
			}
			prompt = append(prompt, one[0])
		}
	}
	path := filepath.Join(dir, sid+".jsonl")
	if mode == "wrong-session" {
		path = filepath.Join(dir, "other-"+sid+".jsonl")
	}
	write := func(s string) {
		if e := os.WriteFile(path, []byte(s), 0600); e != nil {
			os.Exit(74)
		}
	}
	switch mode {
	case "api":
		write(apiErr + "\n")
		select {}
	case "stall":
		select {}
	case "exit":
		os.Exit(0)
	case "retry":
		if !strings.Contains(sid, "-") {
			os.Exit(75)
		}
		data, _ := os.ReadFile(filepath.Join(root, "attempts"))
		if strings.Count(string(data), "\n") < 3 {
			os.Exit(0)
		}
	case "transcript-progress":
		for i := 0; i < 8; i++ {
			progress, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
			if e != nil {
				os.Exit(76)
			}
			_, _ = progress.WriteString(" ")
			_ = progress.Close()
			time.Sleep(30 * time.Millisecond)
		}
	case "pty-progress", "hardcap":
		for i := 0; i < 12; i++ {
			fmt.Print("thinking\n")
			time.Sleep(30 * time.Millisecond)
		}
	}
	text := strings.TrimSuffix(strings.TrimPrefix(string(prompt), "\x1b[200~"), "\x1b[201~")
	if mode == "source-e2e" {
		reply, e := sourceE2EFixtureReply(text, os.Getenv("OTTO_ORCH_E2E_CORPUS"))
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(79)
		}
		text = reply
	}
	if strings.HasPrefix(mode, "planner") {
		if strings.HasPrefix(text, "Rewrite the following instruction") {
			if mode == "planner-optimize-error" {
				write(apiErr + "\n")
				select {}
			}
			text = "rewritten prompt"
		} else if mode == "planner-bad" {
			text = "invalid model plan"
		} else {
			text = `[{"action":"spawn_sessions","provider":"grok","count":2}]`
		}
	}
	line, _ := json.Marshal(map[string]any{"message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": text}}}})
	if mode == "transcript-progress" {
		final, e := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
		if e != nil {
			os.Exit(77)
		}
		_, _ = final.WriteString("\n" + string(line) + "\n")
		_ = final.Close()
	} else {
		write(string(line) + "\n")
	}
	if mode == "final-exit" {
		os.Exit(0)
	}
	select {}
}
func privateRunner(t *testing.T, mode string) (*Runner, string, string) {
	t.Helper()
	root := t.TempDir()
	cwd := t.TempDir()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	r, e := NewRunner(RunnerOptions{Binary: exe, PrefixArgs: []string{"-test.run=^TestPrivateClaudePTYFixture$", "--"}, Env: [][2]string{{"OTTO_ORCH_FIXTURE", "1"}, {"OTTO_ORCH_ROOT", root}, {"OTTO_ORCH_MODE", mode}, {"GORACE", "atexit_sleep_ms=0"}}, Roots: transcript.TranscriptRoots{Claude: []transcript.Root{{Dir: root}}}, Home: t.TempDir(), Lifecycle: context.Background()})
	if e != nil {
		t.Fatal(e)
	}
	r.timing = runnerTiming{poll: 5 * time.Millisecond, startup: time.Second, settle: 20 * time.Millisecond, pasteToEnter: 5 * time.Millisecond, write: time.Second, hardCap: time.Second * 3, backoff: 5 * time.Millisecond}
	t.Cleanup(func() {
		r.Close()
		data, _ := os.ReadFile(filepath.Join(root, "attempts"))
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var pid int
			fmt.Sscanf(line, "%d", &pid)
			if pid > 0 && syscall.Kill(pid, 0) == nil {
				t.Errorf("owned child %d remains alive", pid)
			}
		}
	})
	return r, root, cwd
}
func attempts(t *testing.T, root string) []string {
	t.Helper()
	data, e := os.ReadFile(filepath.Join(root, "attempts"))
	if e != nil {
		t.Fatal(e)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}
func TestRealRunnerRoundtripAndProgress(t *testing.T) {
	for _, mode := range []string{"reply", "final-exit", "transcript-progress", "pty-progress", "retry"} {
		t.Run(mode, func(t *testing.T) {
			r, root, cwd := privateRunner(t, mode)
			text, e := r.RunPrompt(context.Background(), "hello\nworld\x1b\r", cwd, nil, 90*time.Millisecond)
			if e != nil || text != "hello\nworld" {
				t.Fatalf("%q %v", text, e)
			}
			want := 1
			if mode == "retry" {
				want = 3
			}
			rows := attempts(t, root)
			if len(rows) != want {
				t.Fatal(rows)
			}
			seen := map[string]bool{}
			for _, row := range rows {
				sid := strings.Fields(row)[1]
				if seen[sid] {
					t.Fatal("reused session", sid)
				}
				seen[sid] = true
			}
		})
	}
}
func TestRealRunnerTerminalAndDeadline(t *testing.T) {
	for _, tc := range []struct {
		mode, detail string
		count        int
	}{{"api", "agent error: model not found", 1}, {"stall", "no transcript progress", 3}, {"exit", "exited before completing a reply", 3}, {"hardcap", "1h hard cap", 3}} {
		t.Run(tc.mode, func(t *testing.T) {
			r, root, cwd := privateRunner(t, tc.mode)
			if tc.mode == "hardcap" {
				r.timing.hardCap = 160 * time.Millisecond
			}
			_, e := r.RunPrompt(context.Background(), "prompt", cwd, nil, 90*time.Millisecond)
			if e == nil || !strings.Contains(e.Error(), tc.detail) {
				t.Fatal(e)
			}
			var domain core.Error
			if !errors.As(e, &domain) || domain.Kind != core.Upstream {
				t.Fatalf("source upstream classification missing: %T %v", e, e)
			}
			if got := len(attempts(t, root)); got != tc.count {
				t.Fatalf("attempts %d != %d", got, tc.count)
			}
		})
	}
}
func TestRealRunnerCancellationAndClose(t *testing.T) {
	for _, mode := range []string{"startup", "stall"} {
		t.Run(mode, func(t *testing.T) {
			r, root, cwd := privateRunner(t, mode)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { _, e := r.RunPrompt(ctx, "x", cwd, nil, time.Second); done <- e }()
			deadline := time.Now().Add(3 * time.Second)
			for {
				data, _ := os.ReadFile(filepath.Join(root, "attempts"))
				if len(data) > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("fixture never started")
				}
				time.Sleep(5 * time.Millisecond)
			}
			cancel()
			select {
			case e := <-done:
				if !errors.Is(e, context.Canceled) {
					t.Fatal(e)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cancel failed to join")
			}
			if len(attempts(t, root)) != 1 {
				t.Fatal("canceled retried")
			}
			r.Close()
			r.Close()
			if _, e := r.RunPrompt(context.Background(), "x", cwd, nil, time.Second); e == nil {
				t.Fatal("closed accepted turn")
			}
		})
	}
}
func TestRealRunnerConcurrentTurns(t *testing.T) {
	r, root, cwd := privateRunner(t, "reply")
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := r.RunPrompt(context.Background(), "x", cwd, nil, time.Second); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if len(attempts(t, root)) != 3 {
		t.Fatal("missing turns")
	}
}

func TestSourceRunnerProductionConstants(t *testing.T) {
	got := sourceTiming()
	if got.poll != 250*time.Millisecond || got.startup != 20*time.Second || got.settle != 600*time.Millisecond || got.pasteToEnter != 200*time.Millisecond || got.write != 120*time.Second || got.hardCap != time.Hour || got.backoff != 3*time.Second || maxAttempts != 3 {
		t.Fatalf("source constants changed: %+v", got)
	}
}
func TestRealRunnerSpawnFailureAndPreCanceled(t *testing.T) {
	r, root, cwd := privateRunner(t, "reply")
	r.options.Binary = filepath.Join(root, "missing-agent")
	if _, e := r.RunPrompt(context.Background(), "x", cwd, nil, time.Second); e == nil {
		t.Fatal("missing binary succeeded")
	}
	if _, e := os.Stat(filepath.Join(root, "attempts")); !os.IsNotExist(e) {
		t.Fatal("spawn failure started fixture", e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := r.RunPrompt(ctx, "x", cwd, nil, time.Second); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestRealRunnerCloseJoinsLiveTurn(t *testing.T) {
	r, root, cwd := privateRunner(t, "stall")
	done := make(chan error, 1)
	go func() { _, e := r.RunPrompt(context.Background(), "x", cwd, nil, time.Second); done <- e }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		data, _ := os.ReadFile(filepath.Join(root, "attempts"))
		if len(data) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fixture never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.Close()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("Close returned before turn joined")
	}
	if len(attempts(t, root)) != 1 {
		t.Fatal("Close retried")
	}
}

func TestRealRunnerLargePromptDoesNotParkOtherWork(t *testing.T) {
	r, _, cwd := privateRunner(t, "slow-read")
	r.timing.write = 5 * time.Second
	prompt := strings.Repeat("large prompt row\n", 8000)
	done := make(chan struct{})
	ticks := make(chan int, 1)
	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		n := 0
		for {
			select {
			case <-ticker.C:
				n++
			case <-done:
				ticks <- n
				return
			}
		}
	}()
	got, e := r.RunPrompt(context.Background(), prompt, cwd, nil, time.Second)
	close(done)
	n := <-ticks
	if e != nil || got != strings.TrimSpace(prompt) {
		t.Fatalf("large prompt len %d, error %v", len(got), e)
	}
	sourceAssert(t, "claude_pty.rs:737", n >= 20)
	if n < 20 {
		t.Fatalf("blocked prompt parked runtime: %d ticks", n)
	}
}
func TestRealRunnerCanonicalCWDAndSilentStartupDeadline(t *testing.T) {
	r, _, cwd := privateRunner(t, "silent")
	r.timing.startup = time.Second
	alias := filepath.Join(t.TempDir(), "repo-alias")
	if e := os.Symlink(cwd, alias); e != nil {
		t.Fatal(e)
	}
	if got, e := r.RunPrompt(context.Background(), "canonical", alias, nil, time.Second); e != nil || got != "canonical" {
		t.Fatal(got, e)
	}
}
func TestRealRunnerPinnedSessionIgnoresSibling(t *testing.T) {
	r, root, cwd := privateRunner(t, "wrong-session")
	if _, e := r.RunPrompt(context.Background(), "never accept sibling", cwd, nil, 60*time.Millisecond); e == nil || !strings.Contains(e.Error(), "no transcript progress") {
		t.Fatal(e)
	}
	if len(attempts(t, root)) != 3 {
		t.Fatal("wrong retry count")
	}
}

func TestRealRunnerCancellationDuringBlockedPromptWrite(t *testing.T) {
	r, root, cwd := privateRunner(t, "blocked-read")
	r.timing.write = 10 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := r.RunPrompt(ctx, strings.Repeat("blocked\n", 20000), cwd, nil, time.Second); done <- e }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		data, _ := os.ReadFile(filepath.Join(root, "attempts"))
		if len(data) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fixture never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(80 * time.Millisecond)
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("blocked write cancellation did not reap owned child")
	}
	if len(attempts(t, root)) != 1 {
		t.Fatal("canceled writer retried")
	}
}

func TestRealRunnerUntrustedActualProcessAndScratchCleanup(t *testing.T) {
	r, root, _ := privateRunner(t, "reply")
	// The source policy intentionally rejects a writable ancestor of HOME.
	// Put fixture state in Claude's actual granted subtree, rather than adding
	// writable roots or weakening the policy for an unrelated temporary path.
	home := filepath.Join(root, "home")
	projects := filepath.Join(home, ".claude", "projects")
	if e := os.MkdirAll(projects, 0700); e != nil {
		t.Fatal(e)
	}
	r.options.Home = home
	r.options.Roots.Claude = []transcript.Root{{Dir: projects}}
	for i, pair := range r.options.Env {
		if pair[0] == "OTTO_ORCH_ROOT" {
			r.options.Env[i][1] = projects
		}
	}
	scratchRoot := t.TempDir()
	r.options.ScratchRoot = scratchRoot
	reply, e := r.RunAgentUntrusted(context.Background(), "safe untrusted prompt", nil, time.Second)
	if e != nil || reply != "safe untrusted prompt" {
		t.Fatal(reply, e)
	}
	rows := attempts(t, projects)
	if len(rows) != 1 {
		t.Fatal("untrusted runner did not execute exactly one process")
	}
	var pid int
	fmt.Sscanf(rows[0], "%d", &pid)
	if syscall.Kill(pid, 0) == nil {
		t.Fatal("untrusted child remains alive")
	}
	dirs, e := os.ReadDir(scratchRoot)
	if e != nil || len(dirs) != 0 {
		t.Fatalf("owned scratch remains: %v %v", dirs, e)
	}
}
