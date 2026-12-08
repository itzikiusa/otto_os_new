package vaultdocs

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"otto/internal/core"
	"otto/internal/meta"
	"otto/internal/textutil"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

type publicTrace struct {
	Role, Path, Tag string
	PID             int
	First           bool
}

// Selected only by an explicit private provider override below. Files and the
// condition-based pause protocol are confined to fixture-created directories.
func TestVaultDocsPublicPrivateProviderProcess(t *testing.T) {
	if os.Getenv("OTTO_VAULTDOCS_PUBLIC_FIXTURE") != "1" {
		return
	}
	if os.Getenv("OTTO_E2E") != "0" {
		t.Fatal("private provider must retain its original OTTO_E2E=0 environment")
	}
	cwd, e := os.Getwd()
	if e != nil {
		t.Fatal(e)
	}
	tag := "a"
	if len(flag.Args()) > 0 {
		tag = flag.Args()[0]
	}
	reader := bufio.NewReader(os.Stdin)
	var buffer strings.Builder
	doneRE := regexp.MustCompile("to `([^`]+)`\\. Writing this file ends your turn")
	noteRE := regexp.MustCompile("(?:refining the note|SAME note) `([^`]+)`")
	draftRE := regexp.MustCompile("Write DRAFT notes ONLY under `([^`]+)`")
	resultsRE := regexp.MustCompile("FINALLY, write a results file to this exact filesystem path: `([^`]+)`")
	holdRE := regexp.MustCompile(`HOLD_(?:REFINE|WRITER)\[([A-Z0-9]+)\]`)
	fmt.Println("private public-method provider ready")
	for {
		line, e := reader.ReadString('\n')
		if e != nil {
			return
		}
		line = textutil.StripANSI(line)
		buffer.WriteString(line)
		if !strings.Contains(line, "LAST OF ALL —") {
			continue
		}
		prompt := buffer.String()
		buffer.Reset()
		done := doneRE.FindStringSubmatch(line)
		if len(done) != 2 {
			t.Fatal("private completion contract missing")
		}
		// Accept the paste and the actual Enter before doing work or blocking.
		for {
			entered, e := reader.ReadString('\n')
			if e != nil {
				return
			}
			if strings.TrimSpace(textutil.StripANSI(entered)) == "" {
				break
			}
		}
		role, path, results := "writer", "docs/final.md", ""
		first := false
		if strings.Contains(prompt, "OTTO_TASK: vault_docs_refine") {
			role = "refine"
			match := noteRE.FindStringSubmatch(prompt)
			if len(match) != 2 {
				t.Fatal("private refine path missing")
			}
			path = match[1]
			first = strings.Contains(prompt, "CURRENT CONTENT:")
		} else {
			if strings.Contains(prompt, "OTTO_TASK: vault_docs_summarize") {
				role = "summarizer"
			}
			if d := draftRE.FindStringSubmatch(prompt); len(d) == 2 {
				path = strings.TrimSuffix(d[1], "/") + "/note.md"
			} else if r := resultsRE.FindStringSubmatch(prompt); len(r) == 2 {
				results = r[1]
			} else {
				t.Fatal("private author results missing")
			}
		}
		trace := publicTrace{Role: role, Path: path, Tag: tag, PID: os.Getpid(), First: first}
		raw, e := json.Marshal(trace)
		if e != nil {
			t.Fatal(e)
		}
		file, e := os.OpenFile(os.Getenv("OTTO_VAULTDOCS_PUBLIC_TRACE"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
		if e != nil {
			t.Fatal(e)
		}
		_, e = file.Write(append(raw, '\n'))
		file.Close()
		if e != nil {
			t.Fatal(e)
		}
		if hold := holdRE.FindStringSubmatch(prompt); len(hold) == 2 && role != "summarizer" && (role == "refine" || strings.Contains(path, "/agent-1/") || path == "docs/final.md") {
			dir := os.Getenv("OTTO_VAULTDOCS_PUBLIC_CONTROL")
			once := filepath.Join(dir, hold[1]+".once")
			f, e := os.OpenFile(once, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e == nil {
				f.Close()
				if e = os.WriteFile(filepath.Join(dir, hold[1]+".observed"), nil, 0600); e != nil {
					t.Fatal(e)
				}
				for {
					if _, e = os.Stat(filepath.Join(dir, hold[1]+".release")); e == nil {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
			}
		}
		abs := filepath.Join(cwd, filepath.FromSlash(path))
		if e = os.MkdirAll(filepath.Dir(abs), 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(abs, []byte("# Private "+role+" by "+tag+"\n\nPreserved fixture content.\n"), 0600); e != nil {
			t.Fatal(e)
		}
		if results != "" {
			raw, _ := json.Marshal(map[string]any{"written": []string{path}})
			if e = os.WriteFile(results, raw, 0600); e != nil {
				t.Fatal(e)
			}
		}
		if e = os.WriteFile(done[1], []byte(`{"status":"done","summary":"private turn completed"}`), 0600); e != nil {
			t.Fatal(e)
		}
		fmt.Println("private public-method result published")
	}
}

type publicLiveFixture struct {
	*liveRuntimeFixture
	control, publicTrace string
}

func newPublicLiveFixture(t *testing.T) *publicLiveFixture {
	t.Helper()
	f := newLiveRuntimeFixture(t)
	control, trace := t.TempDir(), filepath.Join(t.TempDir(), "public-turns.jsonl")
	binary, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	script := filepath.Join(t.TempDir(), "private-public-vault-agent")
	quote := func(x string) string { return "'" + strings.ReplaceAll(x, "'", "'\\''") + "'" }
	body := "#!/bin/sh\nexport OTTO_E2E=0\nexport OTTO_VAULTDOCS_PUBLIC_FIXTURE=1\nexport OTTO_VAULTDOCS_PUBLIC_CONTROL=" + quote(control) + "\nexport OTTO_VAULTDOCS_PUBLIC_TRACE=" + quote(trace) + "\nexec " + quote(binary) + " -test.run='^TestVaultDocsPublicPrivateProviderProcess$' -- \"$@\"\n"
	if e = os.WriteFile(script, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	f.s.providers.Reload(map[string]meta.ProviderOverride{"fixture-a": {Cmd: script, Args: []string{"a", "{sid}"}, ResumeArgs: []string{"a", "{sid}"}}, "fixture-b": {Cmd: script, Args: []string{"b", "{sid}"}, ResumeArgs: []string{"b", "{sid}"}}})
	if _, e = f.s.vault.WriteNote(context.Background(), f.workspace.ID, f.vault.ID, "note.md", "# Initial private note\n", nil); e != nil {
		t.Fatal(e)
	}
	return &publicLiveFixture{f, control, trace}
}
func publicWait(t *testing.T, label string, predicate func() bool) {
	t.Helper()
	deadline := time.NewTimer(25 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if predicate() {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("timed out waiting for " + label)
		case <-ticker.C:
		}
	}
}
func (f *publicLiveFixture) traceRows(t *testing.T) []publicTrace {
	t.Helper()
	raw, e := os.ReadFile(f.publicTrace)
	if e != nil {
		t.Fatal(e)
	}
	rows := []publicTrace{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var row publicTrace
		if e = json.Unmarshal([]byte(line), &row); e != nil {
			t.Fatal(e)
		}
		rows = append(rows, row)
	}
	return rows
}
func (f *publicLiveFixture) waitObserved(t *testing.T, token string) {
	t.Helper()
	publicWait(t, "private provider pause", func() bool { _, e := os.Stat(filepath.Join(f.control, token+".observed")); return e == nil })
}
func (f *publicLiveFixture) release(t *testing.T, token string) {
	t.Helper()
	if e := os.WriteFile(filepath.Join(f.control, token+".release"), nil, 0600); e != nil {
		t.Fatal(e)
	}
}
func (f *publicLiveFixture) refine(t *testing.T, prompt string, provider *string) RefineResponse {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, e := f.s.Refine(ctx, f.user, f.workspace.ID, f.vault.ID, RefineRequest{Path: "note.md", Prompt: prompt, Provider: provider})
	if e != nil {
		t.Fatal(e)
	}
	if out.SessionID == "" || out.Reply == "" {
		t.Fatal(out)
	}
	return out
}
func (f *publicLiveFixture) awaitTerminal(t *testing.T, id string) Run {
	t.Helper()
	var run Run
	publicWait(t, "durable terminal run", func() bool {
		row, e := f.s.repo.Get(context.Background(), id)
		if e != nil || row == nil {
			return false
		}
		run, e = RowToRun(*row)
		return e == nil && IsTerminal(run.State)
	})
	return run
}
func TestPublicLiveRefineCreatesResumesSwitchesProviderAndResets(t *testing.T) {
	t.Parallel()
	f := newPublicLiveFixture(t)
	first := f.refine(t, "First complete refinement", runtimeText("fixture-a"))
	second := f.refine(t, "Resume this conversation", nil)
	if second.SessionID != first.SessionID {
		t.Fatal("same provider should resume", first, second)
	}
	switched := f.refine(t, "Switch provider explicitly", runtimeText("fixture-b"))
	if switched.SessionID == first.SessionID {
		t.Fatal("provider switch reused old conversation")
	}
	row, e := f.s.manager.Get(context.Background(), switched.SessionID)
	if e != nil || row.Provider != "fixture-b" || row.CreatedBy != f.user.ID || row.WorkspaceID != f.workspace.ID {
		t.Fatal(row, e)
	}
	reset, e := f.s.ResetRefineSession(context.Background(), f.user, f.workspace.ID, f.vault.ID, "note.md")
	if e != nil || reset.SessionID != nil || reset.Running {
		t.Fatal(reset, e)
	}
	binding, e := f.s.RefineSession(context.Background(), f.user, f.workspace.ID, f.vault.ID, "note.md")
	if e != nil || binding.SessionID != nil || binding.Running {
		t.Fatal("reset tombstone resurrected", binding, e)
	}
	fresh := f.refine(t, "Fresh conversation after detach", runtimeText("fixture-a"))
	if fresh.SessionID == first.SessionID || fresh.SessionID == switched.SessionID || !f.s.manager.IsLive(first.SessionID) || !f.s.manager.IsLive(switched.SessionID) {
		t.Fatal("reset must leave old conversations inspectable")
	}
	traces := f.traceRows(t)
	if len(traces) != 4 || !traces[0].First || traces[1].First || !traces[2].First || !traces[3].First || traces[0].PID != traces[1].PID || traces[2].Tag != "b" {
		t.Fatal(traces)
	}
	rows, e := f.s.repo.ListForVault(context.Background(), f.workspace.ID, f.vault.ID, 50)
	if e != nil || len(rows) != 4 {
		t.Fatal(rows, e)
	}
	for _, r := range rows {
		run, e := RowToRun(r)
		if e != nil || run.Kind != "refine" || run.State != "done" || run.NotePath != "note.md" || len(run.Written) != 1 || run.Written[0] != "note.md" || len(run.Agents) != 1 || run.Agents[0].State != "done" {
			t.Fatal(run, e)
		}
	}
}
func TestPublicLiveRefineBusyDisconnectAndResetFence(t *testing.T) {
	t.Parallel()
	f := newPublicLiveFixture(t)
	token := core.NewID()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, e := f.s.Refine(ctx, f.user, f.workspace.ID, f.vault.ID, RefineRequest{Path: "note.md", Prompt: "HOLD_REFINE[" + token + "] finish even after disconnect", Provider: runtimeText("fixture-a")})
		result <- e
	}()
	f.waitObserved(t, token)
	binding, e := f.s.RefineSession(context.Background(), f.user, f.workspace.ID, f.vault.ID, "note.md")
	if e != nil || !binding.Running || binding.SessionID == nil {
		t.Fatal(binding, e)
	}
	old := *binding.SessionID
	_, e = f.s.Refine(context.Background(), f.user, f.workspace.ID, f.vault.ID, RefineRequest{Path: "note.md", Prompt: "Concurrent busy turn", Provider: runtimeText("fixture-a")})
	var kind core.Error
	if !errors.As(e, &kind) || kind.Kind != core.Conflict {
		t.Fatal("busy turn was not rejected", e)
	}
	if _, e = f.s.ResetRefineSession(context.Background(), f.user, f.workspace.ID, f.vault.ID, "note.md"); e != nil {
		t.Fatal(e)
	}
	newTurn := f.refine(t, "Rebound independent conversation", runtimeText("fixture-b"))
	if newTurn.SessionID == old {
		t.Fatal("reset did not mint fresh conversation")
	}
	cancel()
	if e = <-result; !errors.Is(e, context.Canceled) {
		t.Fatal("disconnected request did not return cancellation", e)
	}
	f.release(t, token)
	publicWait(t, "disconnected turn terminal persistence", func() bool {
		rows, e := f.s.repo.ListForVault(context.Background(), f.workspace.ID, f.vault.ID, 50)
		if e != nil || len(rows) != 2 {
			return false
		}
		for _, r := range rows {
			if r.State != "done" {
				return false
			}
		}
		return true
	})
	binding, e = f.s.RefineSession(context.Background(), f.user, f.workspace.ID, f.vault.ID, "note.md")
	if e != nil || binding.Running || binding.SessionID == nil || *binding.SessionID != newTurn.SessionID || !f.s.manager.IsLive(old) {
		t.Fatal("late old turn clobbered new binding or disconnect killed it", binding, e)
	}
}
func TestPublicLiveStartRunTargetedRetryAndOwnedCancel(t *testing.T) {
	t.Parallel()
	f := newPublicLiveFixture(t)
	ctx := context.Background()
	token := core.NewID()
	run, e := f.s.StartRun(ctx, f.user, f.workspace.ID, f.vault.ID, RunRequest{Prompt: "HOLD_WRITER[" + token + "] document every source path", TargetDir: runtimeText("docs"), Agents: []AgentRequest{{Provider: "fixture-a"}, {Provider: "fixture-a"}}, Summarizer: &SummarizerRequest{Provider: runtimeText("fixture-a")}})
	if e != nil {
		t.Fatal(e)
	}
	f.waitObserved(t, token)
	var before Run
	publicWait(t, "healthy peer settled before targeted retry", func() bool {
		before, _ = f.s.snapshot(run.ID)
		return len(before.Agents) == 2 && before.Agents[0].SessionID != nil && before.Agents[1].SessionID != nil && before.Agents[1].State == "done"
	})
	old, peer := *before.Agents[0].SessionID, *before.Agents[1].SessionID
	if e = f.s.RetryAgent(ctx, f.user, run.ID, 0); e != nil {
		t.Fatal(e)
	}
	final := f.awaitTerminal(t, run.ID)
	if final.State != "done" || final.Summarizer.State != "done" || final.Agents[0].SessionID == nil || *final.Agents[0].SessionID == old || *final.Agents[1].SessionID != peer || final.Agents[0].State != "done" || final.Agents[1].State != "done" {
		t.Fatal(final)
	}
	if f.s.manager.IsLive(old) {
		t.Fatal("targeted old session survived teardown")
	}
	traces := f.traceRows(t)
	counts := map[string]int{}
	for _, trace := range traces {
		counts[trace.Path]++
	}
	prefix := "_drafts/docs-run-" + run.ID
	if counts[prefix+"/agent-1/note.md"] != 2 || counts[prefix+"/agent-2/note.md"] != 1 {
		t.Fatal("healthy peer was rerun", counts)
	}
	cancelToken := core.NewID()
	active, e := f.s.StartRun(ctx, f.user, f.workspace.ID, f.vault.ID, RunRequest{Prompt: "HOLD_WRITER[" + cancelToken + "] await manual cancel", TargetDir: runtimeText("docs"), Agents: []AgentRequest{{Provider: "fixture-a"}}})
	if e != nil {
		t.Fatal(e)
	}
	f.waitObserved(t, cancelToken)
	snapshot, ok := f.s.snapshot(active.ID)
	if !ok || snapshot.Agents[0].SessionID == nil {
		t.Fatal(snapshot)
	}
	sid := *snapshot.Agents[0].SessionID
	if e = f.s.CancelRun(ctx, f.user, active.ID); e != nil {
		t.Fatal(e)
	}
	cancelled := f.awaitTerminal(t, active.ID)
	if cancelled.State != "cancelled" {
		t.Fatal(cancelled)
	}
	// Cancel returns acceptance before its owned teardown settles. Persistence
	// alone is not that barrier: wait for the worker eviction and actual PTY.
	publicWait(t, "owned cancel worker cleanup", func() bool { _, registered := f.s.snapshot(active.ID); return !registered && !f.s.manager.IsLive(sid) })
}
