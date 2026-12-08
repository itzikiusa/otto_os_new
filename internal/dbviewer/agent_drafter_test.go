package dbviewer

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
	"otto/internal/orchestrator"
	"otto/internal/transcript"
)

func TestDBDrafterPrivatePTYProcess(t *testing.T) {
	if os.Getenv("OTTO_DB_DRAFTER_FIXTURE") != "1" {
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
	fmt.Print("private drafter ready\n")
	var prompt []byte
	one := make([]byte, 1)
	for {
		n, e := os.Stdin.Read(one)
		if e != nil {
			os.Exit(72)
		}
		if n > 0 {
			if one[0] == '\r' {
				break
			}
			prompt = append(prompt, one[0])
		}
	}
	root := os.Getenv("OTTO_DB_DRAFTER_ROOT")
	cwd, _ := os.Getwd()
	dir := filepath.Join(root, transcript.EncodeCWD(cwd))
	if os.MkdirAll(dir, 0700) != nil {
		os.Exit(73)
	}
	if os.WriteFile(filepath.Join(root, "captured-prompt"), prompt, 0600) != nil {
		os.Exit(74)
	}
	line, _ := json.Marshal(map[string]any{"message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "SELECT fixture"}}}})
	if os.WriteFile(filepath.Join(dir, sid+".jsonl"), append(line, '\n'), 0600) != nil {
		os.Exit(75)
	}
	select {}
}

func TestAgentSQLDrafterUsesActualPrivatePTYAndSourcePrompt(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	runner := mustValue(orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: mustValue(os.Executable()), PrefixArgs: []string{"-test.run=^TestDBDrafterPrivatePTYProcess$", "--"}, Env: [][2]string{{"OTTO_DB_DRAFTER_FIXTURE", "1"}, {"OTTO_DB_DRAFTER_ROOT", root}, {"GORACE", "atexit_sleep_ms=0"}}, Roots: transcript.TranscriptRoots{Claude: []transcript.Root{{Dir: root}}}, Home: t.TempDir(), Lifecycle: ctx}))
	defer runner.Close()
	drafter := mustValue(NewAgentSQLDrafter(orchestrator.NewOrchestrator(runner), cwd))
	request := DraftContext{Engine: model.Mysql, SchemaSummary: "fixture_table(id int)", Question: "private question", Prior: &FailedAttempt{SQL: "SELECT missing", Error: "unknown column"}}
	got := mustValue(drafter.Draft(ctx, request))
	if got != "SELECT fixture" {
		t.Fatal(got)
	}
	prompt := string(mustValue(os.ReadFile(filepath.Join(root, "captured-prompt"))))
	for _, part := range []string{"You are a MySQL query author.", "fixture_table(id int)", "Question: private question", "Previous query:\nSELECT missing\nEngine error:\nunknown column\n"} {
		if !strings.Contains(prompt, part) {
			t.Fatal("source prompt component missing", part)
		}
	}
}
