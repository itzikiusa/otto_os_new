package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"otto/internal/plugins/protocol"
)

// This test-binary entry point emulates only the executable's process contract;
// it never invokes an installed CLI, reads provider credentials, or uses a network.
func TestMain(m *testing.M) {
	if os.Getenv("OTTO_PLUGIN_CODEX_TEST_CHILD") == "1" {
		mode := os.Getenv("OTTO_PLUGIN_CODEX_TEST_MODE")
		if mode == "wait" {
			time.Sleep(time.Hour)
			os.Exit(9)
		}
		if mode == "error" {
			fmt.Fprint(os.Stderr, strings.Repeat("é", 400))
			os.Exit(5)
		}
		args := os.Args[1:]
		output := ""
		for i := range args {
			if args[i] == "--output-last-message" && i+1 < len(args) {
				output = args[i+1]
			}
		}
		cwd, _ := os.Getwd()
		raw, _ := json.Marshal(map[string]any{"args": args, "cwd": cwd})
		if output == "" || os.WriteFile(output, raw, 0600) != nil {
			os.Exit(6)
		}
		if mode == "nonzero-result" {
			os.Exit(5)
		}
		os.Exit(0)
	}
	code := m.Run()
	if err := pluginHTTPFeatureFixtures.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close owned plugin HTTP feature template:", err)
		code = 1
	}
	os.Exit(code)
}

func codexFixture(t *testing.T, mode string) HeadlessAgents {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runner, err := WithOwnedCodex(context.Background(), HeadlessAgents{CodexBinary: binary, TempDir: t.TempDir(), Env: append(os.Environ(), "OTTO_PLUGIN_CODEX_TEST_CHILD=1", "OTTO_PLUGIN_CODEX_TEST_MODE="+mode)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := runner.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return runner
}
func TestCodexSourceCommandAndResultFileCleanup(t *testing.T) {
	runner := codexFixture(t, "")
	provider := "codex"
	model := "  fixture-model  "
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	text, err := runner.Run(context.Background(), protocol.AgentRunRequest{Prompt: "--a prompt, not an option", Provider: &provider, Model: &model, Cwd: &cwd})
	if err != nil {
		t.Fatal(err)
	}
	var actual struct {
		Args []string `json:"args"`
		Cwd  string   `json:"cwd"`
	}
	if err := json.Unmarshal([]byte(text), &actual); err != nil {
		t.Fatal(err)
	}
	if len(actual.Args) != 10 {
		t.Fatalf("unexpected argv %#v", actual.Args)
	}
	want := []string{"exec", "--skip-git-repo-check", "--sandbox", "read-only", "--output-last-message", actual.Args[5], "--model", "fixture-model", "--", "--a prompt, not an option"}
	if !reflect.DeepEqual(actual.Args, want) {
		t.Fatalf("source Codex args %#v", actual.Args)
	}
	if actual.Cwd != cwd {
		t.Fatal("cwd lost", actual.Cwd)
	}
	if files, err := os.ReadDir(runner.TempDir); err != nil || len(files) != 0 {
		t.Fatal("result file retained", files, err)
	}
}
func TestCodexNonzeroWithResultStillReturnsActualResult(t *testing.T) {
	runner := codexFixture(t, "nonzero-result")
	provider := "codex"
	if result, err := runner.Run(context.Background(), protocol.AgentRunRequest{Prompt: "fixture", Provider: &provider}); err != nil || !strings.Contains(result, "fixture") {
		t.Fatal("source nonzero-with-result contract lost", result, err)
	}
}
func TestCodexFailureAndCancellationAreNotSuccess(t *testing.T) {
	provider := "codex"
	runner := codexFixture(t, "error")
	result, err := runner.Run(context.Background(), protocol.AgentRunRequest{Prompt: "fixture", Provider: &provider})
	if err == nil || result != "" || !strings.Contains(err.Error(), "é") {
		t.Fatal("failed executable reported success", result, err)
	}
	if len([]rune(err.Error())) > 400 {
		t.Fatal("stderr error disclosure was not bounded")
	}
	runner = codexFixture(t, "wait")
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := runner.Run(ctx, protocol.AgentRunRequest{Prompt: "fixture", Provider: &provider}); err == nil {
		t.Fatal("canceled executable reported success")
	}
	if time.Since(started) > 2*time.Second {
		t.Fatal("cancellation did not reap promptly")
	}
	if files, err := os.ReadDir(runner.TempDir); err != nil || len(files) != 0 {
		t.Fatal("canceled run left result files", files, err)
	}
}

func TestClaudeAdapterPassesProgressWindowWithoutWallCap(t *testing.T) {
	marker := errors.New("actual Claude runtime seam reached; no canned result")
	called := false
	runner := HeadlessAgents{Claude: ClaudeRunnerFunc(func(ctx context.Context, req protocol.AgentRunRequest, noProgress time.Duration) (string, error) {
		called = true
		if noProgress != 180*time.Second {
			t.Error("source stall window lost")
		}
		if _, hasDeadline := ctx.Deadline(); hasDeadline {
			t.Error("stall budget converted into wall-clock timeout")
		}
		if req.Cwd == nil || *req.Cwd != "." || req.Prompt != "fixture" {
			t.Error("Claude request defaults lost")
		}
		return "", marker
	})}
	if _, err := runner.Run(context.Background(), protocol.AgentRunRequest{Prompt: "fixture"}); !errors.Is(err, marker) || !called {
		t.Fatal("Claude runtime not delegated", err)
	}
}
