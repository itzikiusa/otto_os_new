package daemon

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestIntegratedGitUsesActualPrivateRepositoryAndPolicies(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
	u, token := seedAccount(t, f, "git-root", true)
	_, outsider := seedAccount(t, f, "git-outsider", false)
	status(t, call(t, f.app.handler, "GET", "/api/v1/git/repos", "", "", nil), 401)
	status(t, call(t, f.app.handler, "GET", "/api/v1/git/repos", "", token, nil), 200)
	path := t.TempDir()
	cmd := exec.Command("git", "-c", "init.defaultBranch=main", "init", path)
	cmd.Env = append(os.Environ(), "HOME="+home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("private git init: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(path, "private-fixture.txt"), []byte("owned test data\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(context.Background(), "Private git workspace", path, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"path": path, "name": "Actual fixture repo"})
	w := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/repos", string(body), token, nil)
	status(t, w, 200)
	id, ok := jsonBody(t, w)["id"].(string)
	if !ok || id == "" {
		t.Fatal(w.Body.String())
	}
	endpoint := "/api/v1/repos/" + id + "/status"
	status(t, call(t, f.app.handler, "GET", endpoint, "", outsider, nil), 403)
	w = call(t, f.app.handler, "GET", endpoint, "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "private-fixture.txt") {
		t.Fatal("real git status missing untracked fixture", w.Body.String())
	}
	status(t, call(t, f.app.handler, "HEAD", endpoint, "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", endpoint+"/not-implemented", "", token, nil), 404)
}
