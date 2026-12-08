package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/dbdrivers/model"
	"otto/internal/dbviewer"
	"otto/internal/meta"
	"otto/internal/transcript"
)

func TestDaemonOrchestratorBinarySourceSelectionAndNoConstructorSpawn(t *testing.T) {
	home := t.TempDir()
	marker := filepath.Join(home, "must-not-spawn")
	binary := filepath.Join(home, "private constructor executable")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 91\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", " \t\n", binary} {
		options := BootOptions{Home: func() (string, bool) { return home, true }, ProviderHost: meta.Host{LookupEnv: func(name string) (string, bool) {
			if name == "CLAUDE_BIN" {
				return value, true
			}
			return "", false
		}}}
		want := "claude"
		if strings.TrimSpace(value) != "" {
			want = value
		}
		if got := orchestratorBinary(options); got != want {
			t.Fatalf("source binary %q want %q", got, want)
		}
		runtime, err := composeOrchestrator(context.Background(), options)
		if err != nil {
			t.Fatal(err)
		}
		runtime.Close()
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("constructor launched CLI", err)
	}
	if runtime, err := composeOrchestrator(context.Background(), BootOptions{}); err == nil || runtime != nil {
		t.Fatal("implicit real HOME accepted")
	}
}

// This process is reachable only through an explicitly selected private wrapper.
// It writes source-shaped Claude transcript records over a genuine PTY.
func TestDaemonOrchestratorPrivatePTYProcess(t *testing.T) {
	if os.Getenv("OTTO_DAEMON_ORCHESTRATOR_FIXTURE") != "1" {
		return
	}
	raw := exec.Command("/bin/stty", "raw", "-echo")
	raw.Stdin = os.Stdin
	raw.Stdout = os.Stdout
	raw.Stderr = os.Stderr
	if raw.Run() != nil {
		os.Exit(71)
	}
	sid := ""
	for i, arg := range os.Args {
		if arg == "--session-id" && i+1 < len(os.Args) {
			sid = os.Args[i+1]
		}
	}
	if sid == "" {
		os.Exit(72)
	}
	fmt.Print("private composed Claude fixture ready\n")
	var prompt []byte
	one := make([]byte, 1)
	for {
		n, err := os.Stdin.Read(one)
		if err != nil {
			os.Exit(73)
		}
		if n > 0 {
			if one[0] == '\r' {
				break
			}
			prompt = append(prompt, one[0])
		}
	}
	home := os.Getenv("HOME")
	cwd, err := os.Getwd()
	if err != nil {
		os.Exit(74)
	}
	capture, _ := json.Marshal(map[string]string{"cwd": cwd, "prompt": string(prompt)})
	if os.WriteFile(filepath.Join(home, "captured-turn"), capture, 0600) != nil {
		os.Exit(75)
	}
	if strings.Contains(string(prompt), "HANG") {
		if os.WriteFile(filepath.Join(home, "blocked-turn"), []byte("started"), 0600) != nil {
			os.Exit(76)
		}
		select {}
	}
	dir := filepath.Join(transcript.DefaultClaudeRoot(home), transcript.EncodeCWD(cwd))
	if os.MkdirAll(dir, 0700) != nil {
		os.Exit(77)
	}
	line, _ := json.Marshal(map[string]any{"message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "SELECT private_fixture"}}}})
	if os.WriteFile(filepath.Join(dir, sid+".jsonl"), append(line, '\n'), 0600) != nil {
		os.Exit(78)
	}
	select {}
}

func TestDaemonOrchestratorActualDrafterPTYAndCloseJoins(t *testing.T) {
	home := t.TempDir()
	neutral := t.TempDir()
	t.Setenv("TMPDIR", neutral)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	wrapper := filepath.Join(t.TempDir(), "private claude fixture")
	script := "#!/bin/sh\nexport OTTO_DAEMON_ORCHESTRATOR_FIXTURE=1\nexport GORACE=atexit_sleep_ms=0\nexec " + quote(executable) + " -test.run='^TestDaemonOrchestratorPrivatePTYProcess$' -- \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	options := BootOptions{Home: func() (string, bool) { return home, true }, ProviderHost: meta.Host{LookupEnv: func(name string) (string, bool) {
		switch name {
		case "CLAUDE_BIN":
			return wrapper, true
		case "PATH":
			return "/usr/bin:/bin", true
		}
		return "", false
	}}}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	runtime, err := composeOrchestrator(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	result, err := runtime.drafter.Draft(ctx, dbviewer.DraftContext{Engine: model.Mysql, SchemaSummary: "private_fixture(id int)", Question: "private database question"})
	if err != nil || result != "SELECT private_fixture" {
		t.Fatal(result, err)
	}
	raw, err := os.ReadFile(filepath.Join(home, "captured-turn"))
	if err != nil {
		t.Fatal(err)
	}
	var captured map[string]string
	if err := json.Unmarshal(raw, &captured); err != nil {
		t.Fatal(err)
	}
	actualNeutral, _ := filepath.EvalSymlinks(neutral)
	if captured["cwd"] != actualNeutral {
		t.Fatal("drafter did not use neutral temp cwd", captured["cwd"], actualNeutral)
	}
	for _, text := range []string{"You are a MySQL query author.", "private_fixture(id int)", "Question: private database question"} {
		if !strings.Contains(captured["prompt"], text) {
			t.Fatal("missing source prompt", text)
		}
	}
	pending := make(chan error, 1)
	go func() {
		_, err := runtime.orchestrator.RunAgent(ctx, "HANG private turn", neutral, nil, time.Minute)
		pending <- err
	}()
	deadline := time.Now().Add(4 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(home, "blocked-turn")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("private PTY never received blocked turn")
		}
		time.Sleep(5 * time.Millisecond)
	}
	closed := make(chan struct{})
	go func() { runtime.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("runtime Close did not join private PTY")
	}
	select {
	case err := <-pending:
		if err == nil {
			t.Fatal("cancelled turn returned fake success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("closed runner left turn caller alive")
	}
	if _, err := runtime.orchestrator.RunAgent(context.Background(), "after close", neutral, nil, time.Second); err == nil {
		t.Fatal("closed runner admitted turn")
	}
}

func TestDaemonOrchestratorRootsUseSourceForSessionWithoutDataDirectory(t *testing.T) {
	home := t.TempDir()
	options := BootOptions{ProviderHost: meta.Host{LookupEnv: func(name string) (string, bool) {
		if name == "OTTO_E2E" {
			return "1", true
		}
		return "", false
	}}}
	roots := orchestratorRoots(options, home)
	if len(roots.Claude) != 0 || len(roots.Codex) != 0 {
		t.Fatal("isolated no-data-dir runner acquired profile roots", roots)
	}
	claude, codex := t.TempDir(), t.TempDir()
	options.ProviderHost.LookupEnv = func(name string) (string, bool) {
		if name == transcript.RootsEnvironment {
			return claude + ":" + codex, true
		}
		if name == "OTTO_E2E" {
			return "1", true
		}
		return "", false
	}
	roots = orchestratorRoots(options, home)
	if len(roots.Claude) != 1 || roots.Claude[0].Dir != claude || len(roots.Codex) != 1 || roots.Codex[0].Dir != codex {
		t.Fatal("explicit source root priority", roots)
	}
}
