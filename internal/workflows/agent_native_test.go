//go:build (darwin || linux) && cgo

package workflows

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/skillinline"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const workflowAgentHelper = "^TestWorkflowAgentProcessHelper$"

// Only the opt-in parent fixture starts this same test binary in a real PTY.
// This fixture publishes real transcript and handoff files, never a production
// canned-result path or an installed CLI. Its arguments contain private roots.
func TestWorkflowAgentProcessHelper(t *testing.T) {
	if flag.Lookup("test.run").Value.String() != workflowAgentHelper {
		return
	}
	a := flag.Args()
	if len(a) < 4 {
		os.Exit(92)
	}
	home, provider, cwd, sid := a[0], a[1], a[2], a[3]
	fmt.Println("private workflow agent ready")
	scan := bufio.NewScanner(os.Stdin)
	scan.Buffer(make([]byte, 4096), 2<<20)
	var prompt strings.Builder
	for scan.Scan() {
		line := strings.TrimSuffix(scan.Text(), "\r")
		prompt.WriteString(line)
		prompt.WriteByte('\n')
		if !strings.Contains(line, "- Stop every background process you started") {
			continue
		}
		text := prompt.String()
		prompt.Reset()
		done := ""
		for _, line := range strings.Split(text, "\n") {
			if _, after, ok := strings.Cut(line, "to: "); ok && strings.Contains(after, "/workflow-context/") {
				done = strings.TrimSpace(after)
			}
		}
		prDraft := len(a) > 4 && a[4] == "private-pr-draft"
		canvasMode := len(a) > 4 && a[4] == "private-canvas"
		noHandoff := prDraft || canvasMode || strings.Contains(text, "WORKFLOW_FIXTURE_NO_HANDOFF")
		if done == "" && !noHandoff {
			os.Exit(93)
		}
		packet, _ := json.Marshal(map[string]any{"prompt": text, "args": a, "cwd": cwd, "done": done})
		if e := os.WriteFile(filepath.Join(home, "observed-"+sid+".json"), packet, 0600); e != nil {
			os.Exit(94)
		}
		if strings.Contains(text, "WORKFLOW_FIXTURE_HANG") {
			continue
		}
		if noHandoff {
			if provider != "claude" {
				os.Exit(102)
			}
			path := filepath.Join(transcript.DefaultClaudeRoot(home), transcript.EncodeCWD(cwd), sid+".jsonl")
			if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
				os.Exit(103)
			}
			user, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
			reply := "private no-handoff reply"
			if prDraft {
				reply = `{"title":"Private pull request","description":"Actual private PTY draft"}`
			}
			if canvasMode {
				reply = "```d2\n東京 -> leaf\n```"
			}
			assistant, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": reply}}}})
			rows := string(user) + "\n" + string(assistant) + "\n"
			if e := os.WriteFile(path, []byte(rows), 0600); e != nil {
				os.Exit(104)
			}
			fmt.Println("private transcript reply published")
			continue
		}
		var path string
		if provider == "claude" {
			path = filepath.Join(transcript.DefaultClaudeRoot(home), transcript.EncodeCWD(cwd), sid+".jsonl")
			if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
				os.Exit(95)
			}
			user, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
			rows := string(user) + "\n" + `{"toolUseResult":{"status":"async_launched","agentId":"child","description":"private delegated task"}}` + "\n" + `{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"parent reply"}]}}` + "\n"
			if e := os.WriteFile(path, []byte(rows), 0600); e != nil {
				os.Exit(96)
			}
			subdir := filepath.Join(filepath.Dir(path), sid, "subagents")
			if e := os.MkdirAll(subdir, 0700); e != nil {
				os.Exit(97)
			}
			if e := os.WriteFile(filepath.Join(subdir, "agent-child.meta.json"), []byte(`{"description":"private delegated task"}`), 0600); e != nil {
				os.Exit(98)
			}
		}
		if e := os.WriteFile(done, []byte("private process handoff"), 0600); e != nil {
			os.Exit(99)
		}
		if provider == "claude" {
			time.Sleep(3 * time.Second)
			f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
			if e != nil {
				os.Exit(100)
			}
			_, e = f.WriteString(`{"type":"user","message":{"role":"user","content":"<task-notification><task-id>child</task-id><status>completed</status></task-notification>"}}` + "\n" + `{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"private final reply"}]}}` + "\n")
			_ = f.Close()
			if e != nil {
				os.Exit(101)
			}
		}
		fmt.Println("private handoff published")
	}
	os.Exit(0)
}

func managedWorkflowFixture(t *testing.T, provider string, mode ...string) (*Service, *Store, *sessionmanager.Manager, string) {
	t.Helper()
	if os.Getenv("OTTO_WORKFLOW_AGENT_NATIVE") != "1" {
		t.Skip("coordinator-only private managed PTY fixture")
	}
	if env := transcript.RootsEnvFromProcess(); env.Explicit != "" || env.Isolated {
		t.Fatal("fixture requires no process transcript-root override; private captured HOME is its only root")
	}
	s, store, _, dir := workflowService(t)
	s.Close()
	home, cwd := t.TempDir(), t.TempDir()
	if e := store.db.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE workspaces SET root_path=? WHERE id='w'", cwd)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	args := []string{"-test.run=" + workflowAgentHelper, "--", home, provider, "{cwd}", "{sid}"}
	args = append(args, mode...)
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{provider: {Cmd: exe, Args: args, ResumeArgs: args, ModelArgs: []string{"model={model}"}}}, meta.Host{LookupEnv: func(key string) (string, bool) {
		if key == "HOME" {
			return home, true
		}
		if key == "PATH" {
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(store.db), s.o.Events, registry, sessionmanager.Options{Home: home, DataDir: dir, Isolated: true})
	turns := agentrun.NewService(manager)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if e := turns.Close(ctx); e != nil {
			t.Error(e)
		}
		if _, _, e := manager.ShutdownForRestart(ctx); e != nil {
			t.Error(e)
		}
	})
	skills, e := skillinline.New(contextengine.NewLibrary(t.TempDir()), home)
	if e != nil {
		t.Fatal(e)
	}
	resolver, e := providerresolve.New(store.db, registry)
	if e != nil {
		t.Fatal(e)
	}
	o := s.o
	o.Providers = resolver
	o.Agents = &AgentHost{Turns: turns, Manager: manager, Providers: registry, Skills: skills, Home: home}
	owned, e := NewService(o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { owned.Close() })
	return owned, store, manager, home
}

func TestWorkflowManagedAgentPTYSourceHandoffAndAssociation(t *testing.T) {
	s, store, m, home := managedWorkflowFixture(t, "fixture")
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Private agent", "", "", Graph{Nodes: []Node{{ID: "agent", Kind: "agent_prompt", Name: "Write", Params: json.RawMessage(`{"provider":"fixture","model":" fixture-model ","prompt":"Execute in this private fixture"}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{"base":"fixture-base"}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess || len(got.Nodes[0].Sessions) != 1 {
		t.Fatal(got)
	}
	sid := got.Nodes[0].Sessions[0]
	row, e := m.Get(ctx, sid)
	if e != nil || row.Status != sessionmodel.Reconnectable {
		t.Fatal(row, e)
	}
	if !strings.Contains(string(row.Meta), `"source":"workflow"`) || !strings.Contains(string(row.Meta), r.ID) {
		t.Fatal(string(row.Meta))
	}
	if !strings.Contains(string(got.Nodes[0].Output), `"reply":"private process handoff"`) || !strings.Contains(string(got.Nodes[0].Output), `"base":"fixture-base"`) {
		t.Fatal(string(got.Nodes[0].Output))
	}
	packet, e := os.ReadFile(filepath.Join(home, "observed-"+*row.ProviderSessionID+".json"))
	if e != nil || !strings.Contains(string(packet), "model=fixture-model") {
		t.Fatal(string(packet), e)
	}
	if m.LiveCount() != 0 {
		t.Fatal("successful source resumable turn was not suspended")
	}
}

func TestWorkflowManagedAgentCloseJoinsAndKillsOwnedPTY(t *testing.T) {
	s, store, m, _ := managedWorkflowFixture(t, "fixture")
	ctx := context.Background()
	wf, e := store.Create(ctx, "w", "Private cancel", "", "", Graph{Nodes: []Node{{ID: "agent", Kind: "agent_prompt", Params: json.RawMessage(`{"provider":"fixture","prompt":"WORKFLOW_FIXTURE_HANG"}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(ctx, StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		row, e := store.GetRun(ctx, r.ID)
		if e != nil {
			t.Fatal(e)
		}
		if len(row.Nodes) > 0 && len(row.Nodes[0].Sessions) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("real OnReady association never persisted", row)
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.Close()
	if m.LiveCount() != 0 {
		t.Fatal("Close returned with owned agent live", m.LiveCount())
	}
}
