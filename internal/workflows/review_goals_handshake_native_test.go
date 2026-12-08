//go:build (darwin || linux) && cgo

package workflows

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"otto/internal/agentrun"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/orderedjson"
	"otto/internal/pty"
	"otto/internal/review"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const workflowReviewProviderHelper = "^TestWorkflowReviewProviderProcessHelper$"

// Private executable protocol only. Database changes come from the real Review
// engine and Workflow driver; this process only writes agent result artifacts.
func TestWorkflowReviewProviderProcessHelper(t *testing.T) {
	if flag.Lookup("test.run").Value.String() != workflowReviewProviderHelper {
		return
	}
	args := flag.Args()
	if len(args) < 3 {
		os.Exit(92)
	}
	folder, sid, cwd := args[0], args[1], args[2]
	fmt.Println("private review and goals provider ready")
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	var prompt strings.Builder
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		prompt.WriteString(line)
		prompt.WriteByte('\n')
		fmt.Println("[Pasted content private fixture]")
		if filepath.IsAbs(line) && strings.HasPrefix(filepath.Base(line), "otto-review-") && strings.HasSuffix(line, ".json") {
			if e := os.WriteFile(line+".tmp", []byte(`[{"path":"a.rs","line":1,"severity":"bug","body":"private verified finding"}]`), 0600); e != nil {
				os.Exit(93)
			}
			if e := os.Rename(line+".tmp", line); e != nil {
				os.Exit(94)
			}
			fmt.Println("private reviewer published")
			continue
		}
		if _, after, ok := strings.Cut(line, "Write the COMPLETE JSON array to the temporary file "); ok {
			fmt.Println("private fixture recognized summary instruction")
			if e := os.MkdirAll(folder, 0700); e != nil {
				fmt.Fprintf(os.Stderr, "private transcript mkdir %q: %v\n", folder, e)
				os.Exit(102)
			}
			accepted, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": prompt.String()}})
			if e := os.WriteFile(filepath.Join(folder, sid+".jsonl"), append(accepted, '\n'), 0600); e != nil {
				os.Exit(103)
			}
			target, _, _ := strings.Cut(after, " first,")
			if !filepath.IsAbs(target) || !strings.HasSuffix(target, ".tmp") {
				os.Exit(95)
			}
			if e := os.WriteFile(target, []byte(`[{"path":"a.rs","line":1,"severity":"high","body":"private verified finding"}]`), 0600); e != nil {
				os.Exit(96)
			}
			if e := os.Rename(target, strings.TrimSuffix(target, ".tmp")); e != nil {
				os.Exit(97)
			}
			completed, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "Private summary completed and published."}}}})
			journal, e := os.OpenFile(filepath.Join(folder, sid+".jsonl"), os.O_APPEND|os.O_WRONLY, 0600)
			if e != nil {
				fmt.Fprintln(os.Stderr, e)
				os.Exit(104)
			}
			if _, e = journal.Write(append(completed, '\n')); e != nil {
				journal.Close()
				fmt.Fprintln(os.Stderr, e)
				os.Exit(105)
			}
			if e = journal.Close(); e != nil {
				os.Exit(106)
			}
			observed, _ := json.Marshal(map[string]any{"args": args, "prompt": prompt.String(), "cwd": cwd, "transcript_path": filepath.Join(folder, sid+".jsonl"), "result_path": strings.TrimSuffix(target, ".tmp")})
			_ = os.WriteFile(filepath.Join(folder, "observed-summary-"+sid+".json"), observed, 0600)
			fmt.Println("private summary published; actual assistant end_turn appended")
			continue
		}
		if !strings.Contains(line, "- Stop every background process you started") {
			continue
		}
		text := prompt.String()
		if !strings.Contains(text, "Assess whether each goal below is met") {
			fmt.Println("private fixture ignored non-goals footer")
			continue
		}
		if e := os.MkdirAll(folder, 0700); e != nil {
			os.Exit(99)
		}
		user, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
		reply := `{"goals":[{"goal":"source invariant","met":true,"score":100,"note":"private actual goal turn"}],"score":100}`
		assistant, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": reply}}}})
		if e := os.WriteFile(filepath.Join(folder, sid+".jsonl"), append(append(user, '\n'), append(assistant, '\n')...), 0600); e != nil {
			os.Exit(100)
		}
		observed, _ := json.Marshal(map[string]any{"args": args, "prompt": text, "cwd": cwd})
		if e := os.WriteFile(filepath.Join(folder, "observed-"+sid+".json"), observed, 0600); e != nil {
			os.Exit(101)
		}
		fmt.Println("private goals transcript published")
	}
	os.Exit(0)
}

// This focused real source handshake isolates accepted-user transcript semantics
// from the combined three-turn pipeline. The fixture bound includes source
// SubmitConfirmFor(1)=45s + IdleConfirm=20s and cleanup; no production timeout changes.
func TestWorkflowReviewActualPrivateSummarizerHandshake(t *testing.T) {
	s, store, host, _, root := workflowReviewNativeFixture(t)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	script := filepath.Join(t.TempDir(), "private-summary-tui")
	shell := `#!/bin/sh
exe=$1
shift
stty -icanon min 1 time 0
exec "$exe" '-test.run=^TestWorkflowReviewProviderProcessHelper$' -- "$@"
`
	if e = os.WriteFile(script, []byte(shell), 0700); e != nil {
		t.Fatal(e)
	}
	folder := filepath.Join(transcript.DefaultClaudeRoot(host.Home), transcript.EncodeCWD(root))
	if e := os.MkdirAll(folder, 0700); e != nil {
		t.Fatal(e)
	}
	args := []string{exe, folder, "{sid}", "{cwd}"}
	s.o.Agents.Providers.Reload(map[string]meta.ProviderOverride{"claude": {Cmd: script, Args: args, ResumeArgs: args}})
	users, e := identity.New(store.db).List(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	var user identity.User
	for _, candidate := range users {
		if candidate.IsRoot {
			user = candidate
			break
		}
	}
	if user.ID == "" {
		t.Fatal("actual root authority missing")
	}
	ws, e := s.o.Workspaces.Get(context.Background(), "w")
	if e != nil {
		t.Fatal(e)
	}
	attempt, e := review.NewSummarizerAttempt(filepath.Join(root, "owned-review-artifacts"), "claude", "")
	if e != nil {
		t.Fatal(e)
	}
	defer attempt.Close()
	metadata, e := orderedjson.Marshal(attempt.Meta)
	if e != nil {
		t.Fatal(e)
	}
	doneFile := attempt.ResultPath()
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	observedHandle := make(chan *pty.Handle, 1)
	readyIDs := make(chan string, 4)
	phases := make(chan agentrun.Phase, 64)
	result, e := s.o.Agents.Turns.RunOwnedSessionTurnWith(ctx, ws, user, agentrun.TurnRequest{Title: "Private source summary handshake", CWD: root, Provider: "claude", Meta: metadata, OnReady: func(id string) {
		select {
		case readyIDs <- id:
		default:
		}
		select {
		case observedHandle <- s.o.Agents.Manager.LiveHandle(id):
		default:
		}
	}, Prompt: attempt.Prompt("Source accepted-user handshake\n" + strings.Repeat("private summary context\n", 300)), StuckAfter: time.Minute}, agentrun.TurnOptions{DoneFile: &doneFile, DoneFileValidator: review.ValidSummaryResult, OnPhase: func(p agentrun.Phase) {
		select {
		case phases <- p:
		default:
		}
	}})
	if result.SessionID != "" {
		defer s.o.Agents.Manager.KillSession(context.Background(), result.SessionID)
	}
	if e != nil {
		phaseList := []agentrun.Phase{}
		for len(phases) > 0 {
			phaseList = append(phaseList, <-phases)
		}
		t.Logf("actual phases: %+v", phaseList)
		latest := ""
		for len(readyIDs) > 0 {
			latest = <-readyIDs
		}
		if latest != "" {
			workflowSummaryHandshakeDiagnostics(t, s, latest, folder, doneFile, attempt.Prompt("Source accepted-user handshake\n"+strings.Repeat("private summary context\n", 300)))
		}
		select {
		case h := <-observedHandle:
			if h != nil {
				waitCtx, stop := context.WithTimeout(context.Background(), 500*time.Millisecond)
				code, waitErr := h.Wait(waitCtx)
				stop()
				tail := h.Scrollback(300)
				if len(tail) > 6000 {
					tail = tail[len(tail)-6000:]
				}
				t.Logf("actual private helper exit=%d wait=%v tail=%q", code, waitErr, tail)
			}
		default:
		}
		t.Fatal("actual summarizer accepted-user/result handshake", result, e)
	}
	if !review.ValidSummaryResult(result.Reply) {
		t.Fatal(result)
	}
	row, e := s.o.Agents.Manager.Get(context.Background(), result.SessionID)
	if e != nil || row.ProviderSessionID == nil {
		t.Fatal(row, e)
	}
	scan := transcript.NewClaudeTail(filepath.Join(folder, *row.ProviderSessionID+".jsonl")).Poll()
	if scan == nil || scan.UserTurns != 1 || scan.CompletedTurns != 1 || !scan.TailIsAssistantEndTurn || scan.LastUserText == nil || !strings.Contains(*scan.LastUserText, "Source accepted-user handshake") {
		t.Fatal(scan)
	}
}

func workflowSummaryHandshakeDiagnostics(t *testing.T, s *Service, id, fixtureFolder, done, prompt string) {
	t.Helper()
	row, e := s.o.Agents.Manager.Get(context.Background(), id)
	if e != nil {
		t.Logf("actual session read id=%q error=%v", id, e)
		return
	}
	psid := ""
	if row.ProviderSessionID != nil {
		psid = *row.ProviderSessionID
	}
	t.Logf("actual session id=%q provider=%q providerSessionID=%q cwd=%q status=%s meta=%s", row.ID, row.Provider, psid, row.CWD, row.Status, row.Meta)
	roots := s.o.Agents.Manager.TranscriptRootsFor(row)
	t.Logf("actual managed transcript roots=%+v", roots)
	entries, listingError := os.ReadDir(fixtureFolder)
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	t.Logf("actual fixture transcript directory=%q entries=%q read=%v", fixtureFolder, names, listingError)
	paths := []string{}
	if row.ProviderSessionID != nil {
		if actual := roots.ClaudeSessionFile(row.CWD, *row.ProviderSessionID); actual != nil {
			paths = append(paths, *actual)
		}
		paths = append(paths, filepath.Join(fixtureFolder, *row.ProviderSessionID+".jsonl"))
		observed, e := os.ReadFile(filepath.Join(fixtureFolder, "observed-summary-"+*row.ProviderSessionID+".json"))
		t.Logf("actual helper observation=%s error=%v", observed, e)
	}
	for _, path := range paths {
		raw, e := os.ReadFile(path)
		scan := transcript.NewClaudeTail(path).Poll()
		t.Logf("actual transcript path=%q bytes=%d read=%v scan=%+v", path, len(raw), e, scan)
		if scan != nil && scan.LastUserText != nil {
			t.Logf("actual accepted needle=%q contained=%t tailUserBytes=%d", agentrun.ConfirmNeedle(prompt), strings.Contains(strings.Join(strings.Fields(*scan.LastUserText), " "), agentrun.ConfirmNeedle(prompt)), len(*scan.LastUserText))
		}
	}
	raw, e := os.ReadFile(done)
	t.Logf("actual result path=%q bytes=%d valid=%t read=%v payload=%s", done, len(raw), review.ValidSummaryResult(string(raw)), e, raw)
}
