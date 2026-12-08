package agentrun

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"otto/internal/meta"
	"otto/internal/textutil"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Helper executable mode is entered only by the private PTY fixture below.
// It records real input turns and actual final messages in native JSONL shape.
func TestManagedNativeFixtureProcess(t *testing.T) {
	if os.Getenv("OTTO_PRIVATE_AGENT_FIXTURE") != "1" {
		return
	}
	args := flag.Args()
	if len(args) == 0 {
		t.Fatal("fixture session ID missing")
	}
	sid := args[0]
	cwd, e := os.Getwd()
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(os.Getenv("HOME"), ".claude", "projects", transcript.EncodeCWD(cwd), sid+".jsonl")
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	file, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer file.Close()
	write := func(role, text string, end bool) {
		msg := map[string]any{"role": role, "content": text}
		if role == "assistant" {
			msg["content"] = []any{map[string]any{"type": "text", "text": text}}
			if end {
				msg["stop_reason"] = "end_turn"
			}
		}
		v := map[string]any{"type": role, "timestamp": time.Now().UTC().Format(time.RFC3339Nano), "message": msg}
		if e := json.NewEncoder(file).Encode(v); e != nil {
			t.Fatal(e)
		}
	}
	if info, e := file.Stat(); e != nil {
		t.Fatal(e)
	} else if info.Size() == 0 {
		write("user", "repeat same prompt", false)
		write("assistant", "OLD reply must never satisfy new turn", true)
	}
	fmt.Println("native fixture ready")
	reader := bufio.NewReader(os.Stdin)
	count := 0
	for {
		line, e := reader.ReadString('\n')
		if e != nil {
			return
		}
		text := strings.TrimSpace(textutil.StripANSI(line))
		if text == "" {
			continue
		}
		count++
		write("user", text, false)
		write("assistant", fmt.Sprintf("native-reply-%d", count), true)
		fmt.Println("native reply recorded")
	}
}
func TestManagedNativeTranscriptBaselineRejectsIdenticalPriorPrompt(t *testing.T) {
	f := newManagedFixture(t, nil)
	binary, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	script := filepath.Join(t.TempDir(), "native-fixture")
	body := "#!/bin/sh\nexport OTTO_PRIVATE_AGENT_FIXTURE=1\nexec '" + strings.ReplaceAll(binary, "'", "'\\''") + "' -test.run='^TestManagedNativeFixtureProcess$' -- \"$@\"\n"
	if e := os.WriteFile(script, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	overrides := map[string]meta.ProviderOverride{"claude": {Cmd: script, Args: []string{"{sid}"}, ResumeArgs: []string{"{sid}"}}}
	f.registry.SetSkipPermissions(false, overrides)
	t.Setenv(transcript.RootsEnvironment, filepath.Join(f.home, ".claude", "projects")+":"+filepath.Join(f.home, ".codex", "sessions"))
	t.Setenv("OTTO_E2E", "0")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req := f.request("repeat same prompt")
	req.Provider = "claude"
	req.OnReady = func(id string) {
		row, e := f.manager.Get(ctx, id)
		if e != nil {
			t.Error(e)
			return
		}
		if row.ProviderSessionID == nil {
			t.Error("missing actual provider UUID")
			return
		}
		path := filepath.Join(f.home, ".claude", "projects", transcript.EncodeCWD(f.ws.RootPath), *row.ProviderSessionID+".jsonl")
		deadline := time.Now().Add(5 * time.Second)
		for {
			if bytes, e := os.ReadFile(path); e == nil && transcript.ScanClaude(string(bytes)).CompletedTurns == 1 {
				return
			}
			if !time.Now().Before(deadline) {
				t.Error("native fixture baseline missing")
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	first, e := f.service.RunSessionTurn(ctx, f.ws, f.user, req)
	if e != nil || first.Reply != "native-reply-1" {
		t.Fatal(first, e)
	}
	req.OnReady = nil
	req.ExistingSessionID = &first.SessionID
	second, e := f.service.RunSessionTurn(ctx, f.ws, f.user, req)
	if e != nil || second.SessionID != first.SessionID || second.Reply != "native-reply-2" {
		t.Fatal(second, e)
	}
}
