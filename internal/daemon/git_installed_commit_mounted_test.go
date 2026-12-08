//go:build (darwin || linux) && !otto_git_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/gitcmd"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestInstalledGitCommitMountedRoute(t *testing.T) {
	packages := os.Getenv("OTTO_TEST_GIT_HISTORY_ACTIVE_ROOT")
	if packages == "" {
		t.Skip("supply the private verified Git rc.6 activation root")
	}
	pkg, ok := spa.NewFirstPartyPluginUI(packages).ResolveActive("git")
	if !ok || pkg.Version != "v0.9.6-rc.6" || pkg.Worker.SHA256 != "c2346e652bb152e38beb6affa5526e51f5d02cfeeeeeb8ae1388e074431ea62c" {
		t.Fatal("fixture requires the exact verified Git rc.6 worker")
	}
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(tmp, "repo")
	home := filepath.Join(tmp, "home")
	bin := filepath.Join(tmp, "shim")
	for _, dir := range []string{repo, home, bin} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("OTTO_GIT_COMMIT_GRAPH", "0")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(realGit, args...)
		gitcmd.Harden(cmd)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	git("config", "user.name", "Commit Fixture")
	git("config", "user.email", "commit@example.invalid")
	write(filepath.Join(repo, "a.txt"), "v1\n")
	git("add", "--all")
	git("commit", "-m", "c1")

	witness := filepath.Join(tmp, "witness")
	dropAck := filepath.Join(tmp, "drop-ack")
	shellWord := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	script := "#!/bin/sh\n" +
		"case \"$1\" in commit)\n" +
		"  if [ \"$OTTO_GIT_IN_WORKER_GROUP\" = 1 ]; then path=worker; else path=native; fi\n" +
		"  printf '%s:%s\\n' \"$path\" \"$1\" >> " + shellWord(witness) + "\n" +
		"  if [ \"$path\" = worker ] && [ -f " + shellWord(dropAck) + " ]; then\n" +
		"    " + shellWord(realGit) + " \"$@\" || exit $?\n" +
		"    kill -KILL \"$PPID\"\n" +
		"    exit 0\n" +
		"  fi;;\nesac\nexec " + shellWord(realGit) + " \"$@\"\n"
	shim := filepath.Join(bin, "git")
	write(shim, script)
	if err := os.Chmod(shim, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	trace := func() string {
		raw, err := os.ReadFile(witness)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(raw)
	}

	f := integrated(t, func(_ *state.Store, opts *BootOptions) {
		opts.Environment = append(opts.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+packages, "OTTO_GIT_COMMIT_PREVIEW_REPO="+repo)
	})
	ctx := context.Background()
	owner, ownerToken := seedAccount(t, f, "commit-owner", false)
	editor, editorToken := seedAccount(t, f, "commit-editor", false)
	viewer, viewerToken := seedAccount(t, f, "commit-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "commit-outsider", false)
	ungranted, ungrantedToken := seedAccount(t, f, "commit-ungranted", false)
	for _, id := range []string{owner.ID, editor.ID, viewer.ID, outsider.ID} {
		if err := f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Git, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	wsRepo := workspaces.New(f.store)
	ws, err := wsRepo.Create(ctx, "Commit workspace", repo, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{editor.ID, ungranted.ID} {
		if err := wsRepo.SetMember(ctx, ws.ID, id, workspaces.Editor); err != nil {
			t.Fatal(err)
		}
	}
	if err := wsRepo.SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	registration, err := json.Marshal(map[string]string{"path": repo})
	if err != nil {
		t.Fatal(err)
	}
	r := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/repos", string(registration), ownerToken, nil)
	status(t, r, http.StatusOK)
	id, ok := jsonBody(t, r)["id"].(string)
	if !ok || id == "" {
		t.Fatal(r.Body.String())
	}
	url := "/api/v1/repos/" + id + "/commit"

	write(filepath.Join(repo, "a.txt"), "v2\n")
	git("add", "a.txt")

	// Denied actors never reach Git.
	for _, tc := range []struct {
		token string
		code  int
	}{{"", 401}, {viewerToken, 403}, {outsiderToken, 403}, {ungrantedToken, 403}} {
		status(t, call(t, f.app.handler, "POST", url, `{"message":"denied"}`, tc.token, nil), tc.code)
	}
	if trace() != "" {
		t.Fatalf("denied commit request reached Git: %q", trace())
	}

	// Owner commits via worker and receives exact HEAD SHA.
	before := trace()
	r = call(t, f.app.handler, "POST", url, `{"message":"c2"}`, ownerToken, nil)
	status(t, r, http.StatusOK)
	sha, _ := jsonBody(t, r)["sha"].(string)
	if got := strings.TrimPrefix(trace(), before); got != "worker:commit\n" || sha == "" || sha != git("rev-parse", "HEAD") {
		t.Fatalf("owner commit did not use worker: trace=%q sha=%q head=%q", got, sha, git("rev-parse", "HEAD"))
	}

	// Editor amends (--no-edit) via worker.
	write(filepath.Join(repo, "b.txt"), "b\n")
	git("add", "b.txt")
	before = trace()
	r = call(t, f.app.handler, "POST", url, `{"message":"","amend":true}`, editorToken, nil)
	status(t, r, http.StatusOK)
	sha, _ = jsonBody(t, r)["sha"].(string)
	if got := strings.TrimPrefix(trace(), before); got != "worker:commit\n" || sha != git("rev-parse", "HEAD") {
		t.Fatalf("editor amend did not use worker: trace=%q sha=%q head=%q", got, sha, git("rev-parse", "HEAD"))
	}

	// Configured pre-commit hook stays host-owned (native).
	hook := filepath.Join(repo, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	write(hook, "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(hook, 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(repo, "c.txt"), "c\n")
	git("add", "c.txt")
	before = trace()
	status(t, call(t, f.app.handler, "POST", url, `{"message":"hook-native"}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native:commit\n" {
		t.Fatalf("pre-commit hook repo dispatched to worker: %q", got)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}

	// Configured signing key stays host-owned (native).
	git("config", "user.signingkey", "TESTKEY")
	write(filepath.Join(repo, "d.txt"), "d\n")
	git("add", "d.txt")
	before = trace()
	status(t, call(t, f.app.handler, "POST", url, `{"message":"signing-cfg-native","sign":false}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native:commit\n" {
		t.Fatalf("signing-configured repo dispatched to worker: %q", got)
	}
	git("config", "--unset", "user.signingkey")

	// Promisor repo stays host-owned (native).
	git("config", "remote.origin.promisor", "true")
	write(filepath.Join(repo, "e.txt"), "e\n")
	git("add", "e.txt")
	before = trace()
	status(t, call(t, f.app.handler, "POST", url, `{"message":"promisor-native"}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native:commit\n" {
		t.Fatalf("promisor commit dispatched to worker: %q", got)
	}
	git("config", "--unset", "remote.origin.promisor")

	// Lost worker acknowledgment consumes mutation (HTTP 502, single worker witness, HEAD advanced, no replay).
	prevHead := git("rev-parse", "HEAD")
	write(filepath.Join(repo, "f.txt"), "f\n")
	git("add", "f.txt")
	write(dropAck, "1")
	before = trace()
	ambiguous := call(t, f.app.handler, "POST", url, `{"message":"lost-ack"}`, editorToken, nil)
	status(t, ambiguous, http.StatusBadGateway)
	if got := strings.TrimPrefix(trace(), before); got != "worker:commit\n" ||
		git("rev-parse", "HEAD") == prevHead ||
		!strings.Contains(ambiguous.Body.String(), "Refresh repository status before retrying.") {
		t.Fatalf("lost ack did not preserve single applied commit: trace=%q head=%s prev=%s body=%s", got, git("rev-parse", "HEAD"), prevHead, ambiguous.Body.String())
	}
}
