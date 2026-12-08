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

func TestInstalledGitCheckoutMountedRoute(t *testing.T) {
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
	git("config", "user.name", "Checkout Fixture")
	git("config", "user.email", "checkout@example.invalid")
	write(filepath.Join(repo, "a.txt"), "main\n")
	git("add", "--all")
	git("commit", "-m", "c1")
	git("checkout", "-b", "feature-x")
	write(filepath.Join(repo, "b.txt"), "feature\n")
	git("add", "--all")
	git("commit", "-m", "c2")
	git("checkout", "main")

	witness := filepath.Join(tmp, "witness")
	dropAck := filepath.Join(tmp, "drop-ack")
	shellWord := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	script := "#!/bin/sh\n" +
		"case \"$1\" in checkout)\n" +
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
		opts.Environment = append(opts.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+packages, "OTTO_GIT_CHECKOUT_PREVIEW_REPO="+repo)
	})
	ctx := context.Background()
	owner, ownerToken := seedAccount(t, f, "checkout-owner", false)
	editor, editorToken := seedAccount(t, f, "checkout-editor", false)
	viewer, viewerToken := seedAccount(t, f, "checkout-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "checkout-outsider", false)
	ungranted, ungrantedToken := seedAccount(t, f, "checkout-ungranted", false)
	for _, id := range []string{owner.ID, editor.ID, viewer.ID, outsider.ID} {
		if err := f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Git, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	wsRepo := workspaces.New(f.store)
	ws, err := wsRepo.Create(ctx, "Checkout workspace", repo, owner.ID)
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
	url := "/api/v1/repos/" + id + "/checkout"

	// Denied actors never reach Git.
	for _, tc := range []struct {
		token string
		code  int
	}{{"", 401}, {viewerToken, 403}, {outsiderToken, 403}, {ungrantedToken, 403}} {
		status(t, call(t, f.app.handler, "POST", url, `{"branch":"feature-x"}`, tc.token, nil), tc.code)
	}
	if trace() != "" {
		t.Fatalf("denied checkout request reached Git: %q", trace())
	}

	// Owner and Editor switch existing local branches via worker.
	before := trace()
	r = call(t, f.app.handler, "POST", url, `{"branch":"feature-x"}`, ownerToken, nil)
	status(t, r, http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "worker:checkout\n" || git("symbolic-ref", "--short", "HEAD") != "feature-x" {
		t.Fatalf("owner checkout did not use worker: trace=%q head=%s", got, git("symbolic-ref", "--short", "HEAD"))
	}
	before = trace()
	r = call(t, f.app.handler, "POST", url, `{"branch":"main"}`, editorToken, nil)
	status(t, r, http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "worker:checkout\n" || git("symbolic-ref", "--short", "HEAD") != "main" {
		t.Fatalf("editor checkout did not use worker: trace=%q head=%s", got, git("symbolic-ref", "--short", "HEAD"))
	}

	// create=true stays host-owned (native).
	before = trace()
	status(t, call(t, f.app.handler, "POST", url, `{"branch":"created-native","create":true}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native:checkout\n" {
		t.Fatalf("create=true checkout dispatched to worker: %q", got)
	}

	// auto_stash=true stays host-owned (native).
	before = trace()
	status(t, call(t, f.app.handler, "POST", url, `{"branch":"main","auto_stash":true}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native:checkout\n" {
		t.Fatalf("auto_stash=true checkout dispatched to worker: %q", got)
	}

	// Configured post-checkout hook stays host-owned (native).
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	write(hook, "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(hook, 0700); err != nil {
		t.Fatal(err)
	}
	before = trace()
	status(t, call(t, f.app.handler, "POST", url, `{"branch":"feature-x"}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native:checkout\n" {
		t.Fatalf("post-checkout hook repo dispatched to worker: %q", got)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}

	// Custom core.hooksPath stays host-owned (native).
	git("config", "core.hooksPath", filepath.Join(tmp, "custom-hooks"))
	before = trace()
	status(t, call(t, f.app.handler, "POST", url, `{"branch":"main"}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native:checkout\n" {
		t.Fatalf("custom core.hooksPath repo dispatched to worker: %q", got)
	}
	git("config", "--unset", "core.hooksPath")

	// Promisor repo stays host-owned (native).
	git("config", "remote.origin.promisor", "true")
	before = trace()
	status(t, call(t, f.app.handler, "POST", url, `{"branch":"feature-x"}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native:checkout\n" {
		t.Fatalf("promisor checkout dispatched to worker: %q", got)
	}
	git("config", "--unset", "remote.origin.promisor")

	// Lost worker acknowledgment consumes mutation (HTTP 502, single worker witness, HEAD switched, no replay).
	write(dropAck, "1")
	before = trace()
	ambiguous := call(t, f.app.handler, "POST", url, `{"branch":"main"}`, editorToken, nil)
	status(t, ambiguous, http.StatusBadGateway)
	if got := strings.TrimPrefix(trace(), before); got != "worker:checkout\n" ||
		git("symbolic-ref", "--short", "HEAD") != "main" ||
		!strings.Contains(ambiguous.Body.String(), "Refresh repository status before retrying.") {
		t.Fatalf("lost ack did not preserve single applied checkout: trace=%q head=%s body=%s", got, git("symbolic-ref", "--short", "HEAD"), ambiguous.Body.String())
	}
}
