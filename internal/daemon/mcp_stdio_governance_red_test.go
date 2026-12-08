//go:build !otto_git_plugin_only

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/githttp"
	"otto/internal/gitservice"
	"otto/internal/mcpstdio"
	"otto/internal/secrets"
	"otto/internal/settings"
	"otto/internal/workspaces"
)

// The only replaced dependency is the final Git provider. Real stdio dispatch,
// runtime policy, approvals, self-call credentials, git HTTP RBAC and remote
// refresh remain in the path. Every directory/secret/database is test-owned.
type mcpCommentCounter struct {
	gitservice.GitProvider
	calls atomic.Int32
}

func (p *mcpCommentCounter) Comment(_ context.Context, _ gitservice.RemoteRef, _ uint64, in gitservice.NewPrCommentRequest) (gitservice.PrComment, error) {
	p.calls.Add(1)
	return gitservice.PrComment{ID: "synthetic-comment", Body: in.Body, Replies: []gitservice.PrComment{}}, nil
}

func TestMCPStdioNativeCommentUsesActualGovernance(t *testing.T) {
	clock := newApprovalFixtureClock()
	f := newComposedMCPFixtureWithApprovalClock(t, clock)
	ctx := context.Background()
	rootHumanToken := f.token
	user, humanToken := seedAccount(t, f.boot, "mcp-native-editor", false)
	ws, err := workspaces.New(f.boot.store).Create(ctx, "Native editor workspace", t.TempDir(), user.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.user, f.token, f.workspace = user.ID, humanToken, ws.ID
	if _, err = f.boot.store.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES(?,'git','edit')`, f.user); err != nil {
		t.Fatal(err)
	}
	private := t.TempDir()
	repoPath := filepath.Join(private, "outside-workspace-repo")
	if err := os.Mkdir(repoPath, 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", repoPath}, {"-C", repoPath, "remote", "add", "origin", "https://github.com/synthetic/fixture.git"}} {
		cmd := exec.Command("git", args...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + private, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("private git fixture: %v %s", err, out)
		}
	}
	store := gitservice.NewStore(f.boot.store)
	credentials := secrets.NewFileStore(filepath.Join(private, "secrets"))
	if err := credentials.Put("synthetic-credential", "synthetic-token"); err != nil {
		t.Fatal(err)
	}
	account, err := store.CreateAccount(ctx, gitservice.NewAccount{UserID: f.user, Provider: "github", Label: "Synthetic", Username: "fixture", TokenRef: "synthetic-credential"})
	if err != nil {
		t.Fatal(err)
	}
	remote, provider := "https://github.com/synthetic/fixture.git", "github"
	repo, err := store.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: f.workspace, Name: "Outside", Path: repoPath, RemoteURL: &remote, Provider: &provider, GitAccountID: &account.ID})
	if err != nil {
		t.Fatal(err)
	}
	session := "mcp-governance-native-session"
	if _, err = f.boot.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES(?,?,'agent','shell','Governance','idle',?,?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, session, f.workspace, repoPath, f.user); err != nil {
		t.Fatal(err)
	}
	managed, _, err := f.authority.IssueSessionAPIToken(ctx, f.user, session)
	if err != nil {
		t.Fatal(err)
	}
	policy := authRoutePolicy{store: f.boot.store, grants: f.boot.app.grants}
	counter := &mcpCommentCounter{}
	git, err := githttp.New(githttp.Options{Store: store, Workspaces: workspaces.New(f.boot.store), Secrets: credentials, Events: f.boot.app.eventBus, Lifecycle: ctx,
		Resolve: func(r *http.Request) (auth.Context, error) {
			return f.authority.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		},
		Policy:          githttp.NewPolicy(f.boot.store, func(r *http.Request, a auth.Context, _ string) error { return policy.managedWrite(r, a) }),
		ProviderFactory: func(gitservice.Account, string) (gitservice.GitProvider, error) { return counter, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(git.Close)
	var runtime *mcpRuntime
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observeApprovalWait15(t, r)
		if runtime != nil && runtime.handles(r) {
			runtime.serveHTTP(w, r)
			return
		}
		if git.Handles(r) {
			git.ServeHTTP(w, r)
			return
		}
		f.boot.app.handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	options := f.options
	options.BaseURL = server.URL
	runtime, err = composeMCP(ctx, f.boot.store, f.authority, policy, f.boot.app.sessions, f.boot.app.eventBus, credentials, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runtime.Close)
	put := func(key, value string) {
		t.Helper()
		if err := settings.New(f.boot.store).Put(ctx, key, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	put("mcp_otto_server_enabled", "true")
	put("mcp_require_approval_dangerous", "true")
	run := func(name string) string {
		t.Helper()
		message, _ := json.Marshal(map[string]any{"id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": map[string]any{"repo_id": repo.ID, "pr_number": 7, "body": "Synthetic comment"}}})
		var output bytes.Buffer
		env := map[string]string{"OTTO_MCP_TOKEN": managed, "OTTO_MCP_BASE": server.URL, "OTTO_SESSION_ID": session, "OTTO_WORKSPACE_ID": f.workspace}
		ownedCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		beforeEffects := counter.calls.Load()
		return runMCPWithApprovalClock(t, clock, ownedCtx, func(runCtx context.Context) (string, error) {
			err := mcpstdio.RunTools(runCtx, mcpstdio.ToolsIO{Reader: strings.NewReader(string(message) + "\n"), Writer: &output, InterruptRead: func() {}, InterruptWrite: func() {}}, mcpstdio.Options{
				LookupEnv: func(key string) (string, bool) { value, ok := env[key]; return value, ok }, ReadFile: func(string) ([]byte, error) { return nil, errors.New("no ambient credentials") }, FallbackBase: func() (string, error) { return "", errors.New("no ambient daemon") }, Version: "private-governance-test", Stderr: io.Discard,
				HTTPClient: func(context.Context) (*http.Client, func(), error) { return server.Client(), func() {}, nil },
			})
			return output.String(), err
		}, func() {
			assertActualPendingApproval(t, f.boot.store, "otto.comment_pr", session)
			if counter.calls.Load() != beforeEffects {
				t.Fatal("unapproved virtual wait caused a provider effect")
			}
		})
	}
	put("mcp_otto_server_tools", `[]`)
	denied := run("otto_comment_pr")
	if counter.calls.Load() != 0 {
		t.Fatalf("disabled native comment reached provider %d times: %s", counter.calls.Load(), denied)
	}
	if !strings.Contains(denied, "denied") && !strings.Contains(denied, "not enabled") {
		t.Fatalf("disabled native call did not report denial: %s", denied)
	}
	put("mcp_otto_server_tools", `["comment_pr"]`)
	pending := run("otto_comment_pr")
	if counter.calls.Load() != 0 || !strings.Contains(pending, "pending_approval") {
		t.Fatalf("unapproved native call escaped governance: calls=%d %s", counter.calls.Load(), pending)
	}
	var approvalID string
	if err := f.boot.store.Reader.QueryRow(`SELECT id FROM mcp_approvals WHERE tool='otto.comment_pr' AND status='pending' ORDER BY created_at DESC LIMIT 1`).Scan(&approvalID); err != nil {
		t.Fatal(err)
	}
	decision := call(t, runtime.management, "POST", "/api/v1/mcp/approvals/"+approvalID+"/decide", `{"approved":true}`, rootHumanToken, nil)
	status(t, decision, 200)
	allowed := run("otto_comment_pr")
	if counter.calls.Load() != 1 || !strings.Contains(allowed, "synthetic-comment") {
		t.Fatalf("approved native comment did not execute once: calls=%d %s", counter.calls.Load(), allowed)
	}
	replay := run("otto_comment_pr")
	if counter.calls.Load() != 1 || !strings.Contains(replay, "pending_approval") {
		t.Fatalf("approval reused: calls=%d %s", counter.calls.Load(), replay)
	}
	if _, err = f.boot.store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, session); err != nil {
		t.Fatal(err)
	}
	readOnly := run("otto_comment_pr")
	if counter.calls.Load() != 1 || (!strings.Contains(readOnly, "read-only") && !strings.Contains(readOnly, "read_only")) {
		t.Fatalf("read-only session reached provider: calls=%d %s", counter.calls.Load(), readOnly)
	}
	if _, err = f.boot.store.Writer.Exec(`UPDATE sessions SET meta_json='{}' WHERE id=?`, session); err != nil {
		t.Fatal(err)
	}
	if err := f.boot.store.Reader.QueryRow(`SELECT id FROM mcp_approvals WHERE tool='otto.comment_pr' AND status='pending' ORDER BY created_at DESC LIMIT 1`).Scan(&approvalID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.boot.store.Writer.Exec(`UPDATE workspace_members SET role='viewer' WHERE workspace_id=? AND user_id=?`, f.workspace, f.user); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, runtime.management, "POST", "/api/v1/mcp/approvals/"+approvalID+"/decide", `{"approved":true}`, rootHumanToken, nil), 200)
	noEditor := run("otto_comment_pr")
	if counter.calls.Load() != 1 || !strings.Contains(noEditor, "error") {
		t.Fatalf("approval bypassed native Editor role: calls=%d %s", counter.calls.Load(), noEditor)
	}
}
