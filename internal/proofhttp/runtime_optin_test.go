//go:build proof_runtime && (darwin || linux)

package proofhttp

// Coordinator-only HTTP→actual hardened Git/shared shell process fixtures.
import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/gitcmd"
	"otto/internal/secrets"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func httpFixtureGit(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := gitcmd.HardenedStdCommand(args...)
	gitcmd.TestHermetic(cmd)
	cmd.Dir = root
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(args, err, string(out))
	}
}
func TestProofHTTPSourceActualWorkspaceScopeAndAssembledEvidence(t *testing.T) {
	f := actualHTTPFixture(t)
	root, outside := t.TempDir(), t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	if _, err := f.store.Writer.Exec(`UPDATE workspaces SET root_path=? WHERE id='ws'`, root); err != nil {
		t.Fatal(err)
	}
	id := newHTTPPack(t, f, "task", "actual-worktree")
	base := "/api/v1/proof-packs/" + id + "/assemble"
	raw, _ := json.Marshal(map[string]any{"cwd": outside})
	w := f.request(t, "editor", "POST", base, string(raw))
	if w.Code != 403 {
		t.Fatal("outside workspace source denial", w.Code, w.Body.String())
	}
	var count int
	if err := f.store.Reader.QueryRow(`SELECT count(*) FROM proof_artifacts`).Scan(&count); err != nil || count != 0 {
		t.Fatal("outside path wrote evidence", count, err)
	}
	httpFixtureGit(t, root, "init", "-q")
	httpFixtureGit(t, root, "config", "user.email", "proof@example.invalid")
	httpFixtureGit(t, root, "config", "user.name", "Proof")
	path := filepath.Join(root, "a.txt")
	if err := os.WriteFile(path, []byte("one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	httpFixtureGit(t, root, "add", ".")
	httpFixtureGit(t, root, "commit", "-qm", "base")
	raw, _ = json.Marshal(map[string]any{"cwd": root})
	w = f.request(t, "editor", "POST", base, string(raw))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"diff":{"status":"no_changes"}`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := os.WriteFile(path, []byte("two\n"), 0600); err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(map[string]any{"cwd": root, "commands": []map[string]string{{"cmd": "echo cargo test"}}})
	w = f.request(t, "editor", "POST", base, string(raw))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"passed"`) || !strings.Contains(w.Body.String(), `"files_changed":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := f.store.Reader.QueryRow(`SELECT count(*) FROM proof_artifacts WHERE proof_pack_id=?`, id).Scan(&count); err != nil || count != 2 {
		t.Fatal("real diff+command rows missing", count, err)
	}
}
func TestProofHTTPSourceActualManagedTokenCannotExecuteCommandsBeforePackLookup(t *testing.T) {
	f := actualHTTPFixture(t)
	_, err := f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('private-agent','ws','agent','claude','private','idle',?,'editor','2026-10-01T00:00:00Z','2026-10-01T00:00:00Z')`, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := auth.New(f.store).IssueSessionAPIToken(context.Background(), "editor", "private-agent")
	if err != nil {
		t.Fatal(err)
	}
	f.tokens["agent"] = token
	w := f.request(t, "agent", "POST", "/api/v1/proof-packs/absent/assemble", `{"commands":[{"cmd":"true"}]}`)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "a person signed in") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestProofHTTPSourceActualCIViaConcreteGitlabPrivatePeer(t *testing.T) {
	f := actualHTTPFixture(t)
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	httpFixtureGit(t, root, "init", "-q")
	httpFixtureGit(t, root, "remote", "add", "origin", "https://gitlab.private.invalid/team/repo.git")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.EscapedPath() != "/api/v4/projects/team%2Frepo/merge_requests/7/pipelines" || r.URL.RawQuery != "per_page=5" || r.Header.Get("PRIVATE-TOKEN") != "synthetic-ci-token" {
			t.Errorf("unexpected concrete provider request %s %s", r.Method, r.URL.EscapedPath())
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":1,"status":"success","web_url":"https://gitlab.private.invalid/pipeline/1"}]`))
	}))
	defer server.Close()
	secrets := f.handler.o.Secrets.(*secrets.FileStore)
	if err := secrets.Put("private-ci-ref", "synthetic-ci-token"); err != nil {
		t.Fatal(err)
	}
	_, err := f.store.Writer.Exec(`INSERT INTO git_accounts(id,user_id,provider,label,username,token_ref,api_base_url,created_at) VALUES('ci-account','editor','gitlab','private','editor','private-ci-ref',?,'2026-10-01T00:00:00Z')`, server.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.store.Writer.Exec(`INSERT INTO repos(id,workspace_id,name,path,remote_url,provider,git_account_id,created_at) VALUES('ci-repo','ws','private',?,'https://gitlab.private.invalid/team/repo.git','gitlab','ci-account','2026-10-01T00:00:00Z')`, root)
	if err != nil {
		t.Fatal(err)
	}
	id := newHTTPPack(t, f, "manual", "actual-ci")
	w := f.request(t, "editor", "POST", "/api/v1/proof-packs/"+id+"/ci-refresh", `{"repo_id":"ci-repo","pr_number":7}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"passed"`) || calls.Load() != 1 {
		t.Fatal(w.Code, w.Body.String(), calls.Load())
	}
	var state, status, repo string
	var pr int64
	if err = f.store.Reader.QueryRow(`SELECT json_extract(metadata_json,'$.state'),status FROM proof_artifacts WHERE proof_pack_id=? AND kind='ci'`, id).Scan(&state, &status); err != nil || state != "success" || status != "passed" {
		t.Fatal(state, status, err)
	}
	if err = f.store.Reader.QueryRow(`SELECT repo_id,pr_number FROM proof_packs WHERE id=?`, id).Scan(&repo, &pr); err != nil || repo != "ci-repo" || pr != 7 {
		t.Fatal(repo, pr, err)
	}
}
