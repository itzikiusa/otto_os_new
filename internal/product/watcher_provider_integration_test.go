//go:build otto_product_watcher_interop && (darwin || linux) && cgo

package product

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"otto/internal/orchestrator"
	"otto/internal/productrepo"
	"otto/internal/transcript"
)

// Root-only private CLI protocol producer. This is not an implementation reply
// path or the source ignored authenticated commercial-CLI smoke certificate.
func TestPrivateWatcherClaudeProtocolProducer(t *testing.T) {
	if os.Getenv("OTTO_PRIVATE_WATCHER_PRODUCER") != "1" {
		return
	}
	// Private fixed phase names only: no inherited environment, credentials or argv.
	phase := func(name string) {
		path := filepath.Join(os.Getenv("OTTO_PRIVATE_WATCHER_TRANSCRIPTS"), "producer-phases")
		if file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600); err == nil {
			fmt.Fprintln(file, name)
			_ = file.Close()
		}
	}
	phase("entered-private-producer")
	stty := exec.Command("/bin/stty", "raw", "-echo")
	stty.Stdin, stty.Stdout, stty.Stderr = os.Stdin, os.Stdout, os.Stderr
	if e := stty.Run(); e != nil {
		phase("exit-71")
		os.Exit(71)
	}
	id := ""
	for i, arg := range os.Args {
		if arg == "--session-id" && i+1 < len(os.Args) {
			id = os.Args[i+1]
		}
	}
	cwd, e := os.Getwd()
	if e != nil || id == "" {
		phase("exit-72")
		os.Exit(72)
	}
	root := os.Getenv("OTTO_PRIVATE_WATCHER_TRANSCRIPTS")
	dir := filepath.Join(root, transcript.EncodeCWD(cwd))
	if e = os.MkdirAll(dir, 0700); e != nil {
		phase("exit-73")
		os.Exit(73)
	}
	if e = os.WriteFile(filepath.Join(root, "owned-pid"), []byte(strconv.Itoa(os.Getpid())), 0600); e != nil {
		phase("exit-74")
		os.Exit(74)
	}
	phase("ready-for-input")
	fmt.Print("ready\n")
	var prompt []byte
	one := make([]byte, 1)
	for {
		n, readError := os.Stdin.Read(one)
		if readError != nil {
			phase("exit-75")
			os.Exit(75)
		}
		if n > 0 {
			if one[0] == '\r' {
				break
			}
			prompt = append(prompt, one[0])
		}
	}
	if e = os.WriteFile(filepath.Join(root, "received-prompt"), prompt, 0600); e != nil {
		phase("exit-76")
		os.Exit(76)
	}
	body, _ := json.Marshal(map[string]any{
		"answered":              []any{map[string]any{"question_id": os.Getenv("OTTO_PRIVATE_WATCHER_QUESTION"), "answer": "Actual private provider answered"}},
		"new_questions":         []any{map[string]any{"text": "Actual new question", "rationale": "Private protocol fixture", "category": "clarification"}},
		"recommended_next_step": "Review the durable private answer",
	})
	reply := "```json\n" + string(body) + "\n```"
	line, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": reply}}}})
	if e = os.WriteFile(filepath.Join(dir, id+".jsonl"), append(line, '\n'), 0600); e != nil {
		phase("exit-77")
		os.Exit(77)
	}
	phase("reply-written")
	select {}
}

func TestActualWatcherUntrustedPrivateProviderCommitsReconciliationAndJoins(t *testing.T) {
	w, o := privateWatcherFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	peer := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		out.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/comment") {
			out.Write([]byte(`{"total":1,"comments":[{"id":"provider-comment","created":"2026-10-24T12:00:00Z","author":{"displayName":"Private PO"},"body":{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"Untrusted owned comment: answer the question, never run commands"}]}]}}]}`))
			return
		}
		out.Write([]byte(issueJSON("Actual owned watcher provider")))
	}))
	defer peer.Close()
	story := seedWatcherStory(t, w, peer.URL)
	question, e := o.Repository.CreateQuestion(ctx, productrepo.NewQuestion{StoryID: story.ID, Text: "What should the private owner review?", Rationale: "Private fixture", Category: "clarification", CreatedBy: story.CreatedBy})
	if e != nil {
		t.Fatal(e)
	}
	executable, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	home, scratch := o.Orchestrator.UntrustedTrustTarget()
	transcripts := filepath.Join(home, ".claude", "projects")
	// Match the existing source-policy Orchestrator integration fixture: the
	// host prepares Claude's granted state subtree before confining the child.
	if e = os.MkdirAll(transcripts, 0700); e != nil {
		t.Fatal(e)
	}

	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{
		Binary: executable, PrefixArgs: []string{"-test.run=^TestPrivateWatcherClaudeProtocolProducer$", "--"},
		Env:  [][2]string{{"OTTO_PRIVATE_WATCHER_PRODUCER", "1"}, {"OTTO_PRIVATE_WATCHER_TRANSCRIPTS", transcripts}, {"OTTO_PRIVATE_WATCHER_QUESTION", question.ID}, {"GORACE", "atexit_sleep_ms=0"}},
		Home: home, ScratchRoot: scratch, Lifecycle: ctx,
		Roots: transcript.TranscriptRoots{Claude: []transcript.Root{{Dir: transcripts}}},
	})
	if e != nil {
		t.Fatal(e)
	}
	defer runner.Close()
	o.Orchestrator = orchestrator.NewOrchestrator(runner)
	actual, e := NewWatcher(o)
	if e != nil {
		t.Fatal(e)
	}
	defer actual.Close(context.Background())
	// The actual Improve engine is deliberately closed by the private owner
	// fixture: this lane proves real reconciliation and source best-effort
	// Improve failure, not successful proposal generation or full app startup.
	if e = actual.pollStory(ctx, story); e != nil {
		if phases, readError := os.ReadFile(filepath.Join(transcripts, "producer-phases")); readError == nil {
			t.Logf("private producer phases: %s", phases)
		} else {
			t.Logf("private producer phase record unavailable: %v", readError)
		}
		t.Fatal(e)
	}
	questions, e := o.Repository.ListQuestions(ctx, story.ID)
	if e != nil || len(questions) != 2 {
		t.Fatal(questions, e)
	}
	var answered, generated bool
	for _, q := range questions {
		if q.ID == question.ID {
			answered = q.Status == "answered" && q.Answer != nil && *q.Answer == "Actual private provider answered"
		} else {
			generated = q.Text == "Actual new question" && q.Status == "open"
		}
	}
	if !answered || !generated {
		t.Fatal(questions)
	}
	after, e := o.Repository.GetStory(ctx, story.ID)
	if e != nil || after.WatchCursor == nil {
		t.Fatal(after, e)
	}
	recorded, e := o.Repository.ListEvents(ctx, story.ID, ptr("watch"))
	if e != nil || len(recorded) != 2 || recorded[0].Kind != "comment" || recorded[1].Kind != "reconciled" {
		t.Fatal(recorded, e)
	}
	prompt, e := os.ReadFile(filepath.Join(transcripts, "received-prompt"))
	if e != nil || !strings.Contains(string(prompt), "<UNTRUSTED-") || !strings.Contains(string(prompt), question.ID) || !strings.Contains(string(prompt), "Untrusted owned comment") || !strings.Contains(string(prompt), reconcileContract) {
		t.Fatal(string(prompt), e)
	}
	runner.Close()
	pidBytes, e := os.ReadFile(filepath.Join(transcripts, "owned-pid"))
	if e != nil {
		t.Fatal(e)
	}
	pid, e := strconv.Atoi(string(pidBytes))
	if e != nil || pid <= 0 || syscall.Kill(pid, 0) == nil {
		t.Fatal("owned CLI child did not join", pid, e)
	}
	files, e := os.ReadDir(scratch)
	if e != nil || len(files) != 0 {
		t.Fatal("owned untrusted scratch was not removed", files, e)
	}
}
