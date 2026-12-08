//go:build (darwin || linux) && cgo && !otto_git_plugin_only

package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/agentrun"
	"otto/internal/gitcmd"
	"otto/internal/gitservice"
	"otto/internal/meta"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const mountedWorkflowGitAgent = "^TestWorkflowGitMountedProcessHelper$"

// The root-only parent explicitly selects this test binary as its private
// Claude provider. No installed agent, inherited profile or network is used.
func TestWorkflowGitMountedProcessHelper(t *testing.T) {
	if flag.Lookup("test.run").Value.String() != mountedWorkflowGitAgent {
		return
	}
	args := flag.Args()
	if len(args) < 3 {
		os.Exit(92)
	}
	home, cwd, sid := args[0], args[1], args[2]
	// The actual daemon context/MCP host appends real provider flags after the
	// private fixture's three positional arguments, just as it does for Claude.
	observed, _ := json.Marshal(args)
	if e := os.WriteFile(filepath.Join(home, "mounted-argv-"+sid+".json"), observed, 0600); e != nil {
		os.Exit(97)
	}
	fmt.Println("private mounted workflow agent ready")
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	var prompt strings.Builder
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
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
		reply := `{"title":"Private mounted PR","description":"Actual mounted managed workflow"}`
		if done != "" {
			if e := os.WriteFile(filepath.Join(cwd, "implemented.txt"), []byte("actual private managed change\n"), 0600); e != nil {
				os.Exit(93)
			}
			reply = "Implemented owned workflow change"
			if e := os.WriteFile(done, []byte(reply), 0600); e != nil {
				os.Exit(94)
			}
		}
		transcriptPath := filepath.Join(transcript.DefaultClaudeRoot(home), transcript.EncodeCWD(cwd), sid+".jsonl")
		if e := os.MkdirAll(filepath.Dir(transcriptPath), 0700); e != nil {
			os.Exit(95)
		}
		user, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
		assistant, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": reply}}}})
		if e := os.WriteFile(transcriptPath, append(append(user, '\n'), append(assistant, '\n')...), 0600); e != nil {
			os.Exit(96)
		}
		fmt.Println("private mounted transcript published")
	}
	os.Exit(0)
}
func mountedWorkflowGitCommand(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if os.Getenv("OTTO_WORKFLOW_GIT_MOUNT_NATIVE") != "1" {
		t.Fatal("Git called without root private fixture opt-in")
	}
	cmd := gitcmd.HardenedStdCommand(args...)
	gitcmd.TestHermetic(cmd)
	cmd.Dir = dir
	cmd.Env = append(cmd.Env, "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid")
	output, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("private Git %v: %v: %s", args, e, output)
	}
	return strings.TrimSpace(string(output))
}
func TestIntegratedWorkflowGitPrivateMountedDeclarationAgentAndForge(t *testing.T) {
	if os.Getenv("OTTO_WORKFLOW_GIT_MOUNT_NATIVE") != "1" {
		t.Skip("root-only private mounted Git/PTy/forge fixture")
	}
	if env := transcript.RootsEnvFromProcess(); env.Explicit != "" || env.Isolated {
		t.Fatal("fixture requires private captured HOME only")
	}
	executable, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	credentials := secrets.NewFileStore(t.TempDir())
	var home string
	f := integrated(t, func(store *state.Store, o *BootOptions) {
		home, _ = o.Home()
		o.Secrets = credentials
		o.ProviderHost.ResolvesOnPath = func(program string) bool { return program == executable }
		providers, _ := json.Marshal(map[string]meta.ProviderOverride{"claude": {Cmd: executable, Args: []string{"-test.run=" + mountedWorkflowGitAgent, "--", home, "{cwd}", "{sid}"}, ResumeArgs: []string{"-test.run=" + mountedWorkflowGitAgent, "--", home, "{cwd}", "{sid}"}}})
		if e := settings.New(store).Put(context.Background(), "providers", providers); e != nil {
			t.Fatal(e)
		}
	})
	owner, token := seedAccount(t, f, "mounted-git-workflow", true)
	ctx := context.Background()
	root, bare := t.TempDir(), t.TempDir()
	mountedWorkflowGitCommand(t, root, "init", "-b", "main")
	for _, pair := range [][2]string{{"user.name", "Fixture"}, {"user.email", "fixture@example.invalid"}, {"commit.gpgsign", "false"}, {"core.hooksPath", os.DevNull}, {"core.attributesFile", os.DevNull}, {"remote.pushDefault", "origin"}, {"push.default", "simple"}} {
		mountedWorkflowGitCommand(t, root, "config", pair[0], pair[1])
	}
	if e := os.WriteFile(filepath.Join(root, "seed.txt"), []byte("seed\n"), 0600); e != nil {
		t.Fatal(e)
	}
	mountedWorkflowGitCommand(t, root, "add", "seed.txt")
	mountedWorkflowGitCommand(t, root, "commit", "-m", "initial")
	head := mountedWorkflowGitCommand(t, root, "rev-parse", "HEAD")
	if e := os.WriteFile(filepath.Join(root, "wip.txt"), []byte("main user work\n"), 0600); e != nil {
		t.Fatal(e)
	}
	mountedWorkflowGitCommand(t, bare, "init", "--bare")
	remote := "https://gitlab.fixture/team/private.git"
	mountedWorkflowGitCommand(t, root, "remote", "add", "origin", remote)
	mountedWorkflowGitCommand(t, root, "config", "remote.origin.pushurl", bare)
	// Verify the actual composed Git options resolve pushes to this private bare
	// repository before admitting the workflow, including inherited read-only config.
	local := gitservice.New(root, borrowWorkflowGit(f.app.git).Options)
	pushURL, e := local.RunRead(ctx, []string{"remote", "get-url", "--push", "origin"})
	local.Close()
	if e != nil || strings.TrimSpace(pushURL) != bare {
		t.Fatal("fixture push is not confined", pushURL, e)
	}
	var creates atomic.Int64
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "private-fixture-token" {
			t.Error("actual stored credential omitted")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v4/projects/team/private/merge_requests":
			creates.Add(1)
			var body map[string]string
			if e := json.NewDecoder(r.Body).Decode(&body); e != nil || len(body) != 4 || body["title"] != "Private mounted PR" || body["description"] != "Actual mounted managed workflow" || body["target_branch"] != "main" || !strings.HasPrefix(body["source_branch"], "otto-wf/") {
				t.Error(body, e)
			}
			io.WriteString(w, `{"iid":7,"title":"Private mounted PR","state":"opened","web_url":"https://example.invalid/mounted/7"}`)
		case "GET /api/v4/projects/team/private/merge_requests/7/pipelines":
			io.WriteString(w, `[]`)
		default:
			t.Error("unexpected actual forge request", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	defer peer.Close()
	ws, e := workspaces.New(f.store).Create(ctx, "Mounted Git", root, owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	// Source HTTP account creation still refuses a loopback HTTP API. Trusted
	// private persisted fixture setup below does not claim that guard is bypassed.
	rejected, _ := json.Marshal(map[string]any{"provider": "gitlab", "label": "private", "username": "fixture", "token": "private-fixture-token", "api_base_url": peer.URL})
	status(t, call(t, f.app.handler, "POST", "/api/v1/git/accounts", string(rejected), token, nil), 400)
	if e := credentials.Put("mounted-git-private-key", "private-fixture-token"); e != nil {
		t.Fatal(e)
	}
	base := peer.URL
	account, e := gitservice.NewStore(f.store).CreateAccount(ctx, gitservice.NewAccount{UserID: owner.ID, Provider: "gitlab", TokenRef: "mounted-git-private-key", APIBaseURL: &base})
	if e != nil {
		t.Fatal(e)
	}
	registration, _ := json.Marshal(map[string]string{"path": root, "git_account_id": account.ID, "name": "private"})
	repo := mountedWorkflowDecode[gitservice.Repo](t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/repos", string(registration), token, nil))
	graph := workflows.Graph{Nodes: []workflows.Node{{ID: "start", Kind: "manual_trigger"}, {ID: "implement", Kind: "agent_prompt", Params: json.RawMessage(`{"provider":"claude","prompt":"Implement this private fixture change"}`)}, {ID: "pr", Kind: "git_pr", Params: json.RawMessage(`{"provider":"claude","open":true}`)}}, Edges: []workflows.Edge{{ID: "a", Source: "start", Target: "implement"}, {ID: "b", Source: "implement", Target: "pr"}}}
	create, _ := json.Marshal(map[string]any{"name": "Mounted Git publication", "graph": graph})
	wf := mountedWorkflowDecode[workflows.Workflow](t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/workflows", string(create), token, nil))
	request, _ := json.Marshal(map[string]any{"input": map[string]any{"base": "main", "repos": []any{map[string]string{"repo": repo.ID, "type": "worktree", "name": root}}}})
	run := mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "POST", "/api/v1/workflows/"+wf.ID+"/run", string(request), token, nil))
	// This graph has two real Claude submissions. The implementation turn must
	// also pass the source 20s idle confirmation after its handoff is written;
	// a 20s whole-graph bound expires before that condition can be satisfied.
	// The PR turn has DoneFile=nil and uses transcript completion directly.
	// Bound the fixture by those source stage budgets, without changing the
	// service deadline or extending any provider retry/idle condition.
	fixtureBudget := agentrun.IdleConfirm + 2*agentrun.SubmitConfirmFor(1)
	deadline := time.Now().Add(fixtureBudget)
	var got workflows.WorkflowRun
	for {
		got, e = workflows.NewStore(f.store).GetRun(ctx, run.ID)
		if e != nil {
			t.Fatal(e)
		}
		if got.Status == workflows.RunSuccess || got.Status == workflows.RunError || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if got.Status != workflows.RunSuccess || len(got.Nodes) != 3 {
		t.Fatal("mounted actual Git execution unavailable", got)
	}
	var output struct {
		Opened      bool
		Number      uint64
		URL         string
		OpenedCount uint64 `json:"opened_count"`
	}
	if e := json.Unmarshal(got.Nodes[2].Output, &output); e != nil || !output.Opened || output.Number != 7 || output.OpenedCount != 1 || output.URL != "https://example.invalid/mounted/7" || creates.Load() != 1 {
		t.Fatal(string(got.Nodes[2].Output), creates.Load(), e)
	}
	if now := mountedWorkflowGitCommand(t, root, "rev-parse", "HEAD"); now != head {
		t.Fatal("main checkout was modified")
	}
	if status := mountedWorkflowGitCommand(t, root, "status", "--porcelain", "--", "wip.txt"); status != "?? wip.txt" {
		t.Fatal(status)
	}
	refs := mountedWorkflowGitCommand(t, bare, "for-each-ref", "--format=%(refname)", "refs/heads/otto-wf/"+run.ID)
	if refs != "refs/heads/otto-wf/"+run.ID {
		t.Fatal("actual owned branch was not pushed", refs)
	}
	count := 0
	for _, node := range got.Nodes {
		for _, sid := range node.Sessions {
			row, e := f.app.sessions.Get(ctx, sid)
			if e == nil && row.ProviderSessionID != nil {
				raw, readErr := os.ReadFile(filepath.Join(home, "mounted-argv-"+*row.ProviderSessionID+".json"))
				var args []string
				if readErr != nil || json.Unmarshal(raw, &args) != nil || len(args) < 3 || args[0] != home || args[1] != row.CWD {
					t.Fatal("actual provider argv prefix", readErr, string(raw))
				}
				found := false
				for _, arg := range args[3:] {
					if strings.HasPrefix(arg, "--append-system-prompt-file=") {
						found = true
					}
				}
				if !found {
					t.Fatal("actual daemon context injection absent", args)
				}
			}
			if e != nil || row.Status != sessionmodel.Reconnectable || strings.Contains(row.CWD, root) || !strings.Contains(row.CWD, "workflow-runs/"+run.ID) {
				t.Fatal(row, e)
			}
			count++
		}
	}
	if count != 2 || f.app.sessions.LiveCount() != 0 {
		t.Fatal("actual agent ownership/session teardown", count, f.app.sessions.LiveCount())
	}
}
