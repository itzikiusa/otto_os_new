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

func TestInstalledGitLocalRefsMountedRoutes(t *testing.T) {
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
	git("config", "user.name", "Refs Fixture")
	git("config", "user.email", "refs@example.invalid")
	write(filepath.Join(repo, "a.txt"), "v1\n")
	git("add", "--all")
	git("commit", "-m", "c1")
	c1 := git("rev-parse", "HEAD")

	witness := filepath.Join(tmp, "witness")
	dropAck := filepath.Join(tmp, "drop-ack")
	shellWord := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	script := "#!/bin/sh\n" +
		"verb=$1\n" +
		"case \"$1:$2:$3:$4:$5\" in -c:tag.gpgsign=false:-c:tag.forceSignAnnotated=false:tag) verb=tag;; esac\n" +
		"case \"$verb\" in branch|tag|checkout)\n" +
		"  if [ \"$OTTO_GIT_IN_WORKER_GROUP\" = 1 ]; then path=worker; else path=native; fi\n" +
		"  printf '%s:%s\\n' \"$path\" \"$verb\" >> " + shellWord(witness) + "\n" +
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
		opts.Environment = append(opts.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+packages, "OTTO_GIT_REFS_PREVIEW_REPO="+repo)
	})
	ctx := context.Background()
	owner, ownerToken := seedAccount(t, f, "refs-owner", false)
	editor, editorToken := seedAccount(t, f, "refs-editor", false)
	viewer, viewerToken := seedAccount(t, f, "refs-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "refs-outsider", false)
	ungranted, ungrantedToken := seedAccount(t, f, "refs-ungranted", false)
	for _, id := range []string{owner.ID, editor.ID, viewer.ID, outsider.ID} {
		if err := f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Git, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	wsRepo := workspaces.New(f.store)
	ws, err := wsRepo.Create(ctx, "Refs workspace", repo, owner.ID)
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
	baseURL := "/api/v1/repos/" + id

	// Denied actors never reach Git.
	for _, tc := range []struct {
		token string
		code  int
	}{{"", 401}, {viewerToken, 403}, {outsiderToken, 403}, {ungrantedToken, 403}} {
		status(t, call(t, f.app.handler, "POST", baseURL+"/branch", `{"name":"denied-b"}`, tc.token, nil), tc.code)
		status(t, call(t, f.app.handler, "POST", baseURL+"/tag", `{"name":"denied-t","sha":"`+c1+`"}`, tc.token, nil), tc.code)
	}
	if trace() != "" {
		t.Fatalf("denied ref request reached Git: %q", trace())
	}

	// Owner creates branch via worker; Editor renames branch, creates lightweight & annotated tags, and deletes tag via worker.
	before := trace()
	status(t, call(t, f.app.handler, "POST", baseURL+"/branch", `{"name":"feat/one","start_point":"`+c1+`"}`, ownerToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "worker:branch\n" {
		t.Fatalf("create_branch did not use worker: %q", got)
	}
	before = trace()
	status(t, call(t, f.app.handler, "POST", baseURL+"/branch/rename", `{"from":"feat/one","to":"feat/renamed"}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "worker:branch\n" {
		t.Fatalf("rename_branch did not use worker: %q", got)
	}
	before = trace()
	status(t, call(t, f.app.handler, "POST", baseURL+"/tag", `{"name":"v0.1.0","sha":"`+c1+`"}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "worker:tag\n" {
		t.Fatalf("create_tag did not use worker: %q", got)
	}
	before = trace()
	status(t, call(t, f.app.handler, "POST", baseURL+"/tag", `{"name":"v0.2.0","sha":"`+c1+`","message":"Release 0.2"}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "worker:tag\n" {
		t.Fatalf("create_annotated_tag did not use worker: %q", got)
	}
	before = trace()
	status(t, call(t, f.app.handler, "POST", baseURL+"/tag/delete", `{"name":"v0.1.0"}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "worker:tag\n" {
		t.Fatalf("delete_tag did not use worker: %q", got)
	}

	// A creation without a message still follows stock Git's signing policy.
	// The private editor forces a settled refusal if stock Git needs a message.
	editorShim := filepath.Join(tmp, "refuse-tag-message")
	write(editorShim, "#!/bin/sh\nexit 79\n")
	if err := os.Chmod(editorShim, 0700); err != nil {
		t.Fatal(err)
	}
	git("config", "core.editor", editorShim)
	git("config", "tag.gpgsign", "true")
	before = trace()
	signed := call(t, f.app.handler, "POST", baseURL+"/tag", `{"name":"signed-by-config","sha":"`+c1+`"}`, editorToken, nil)
	if got := strings.TrimPrefix(trace(), before); got != "native:tag\n" || signed.Code != http.StatusBadGateway ||
		git("tag", "--list", "signed-by-config") != "" {
		t.Fatalf("signed tag request bypassed stock policy: trace=%q status=%d body=%s", got, signed.Code, signed.Body.String())
	}
	git("config", "--unset", "tag.gpgsign")
	git("config", "--unset", "core.editor")

	// Combined checkout=true must stay host-owned (native).
	before = trace()
	status(t, call(t, f.app.handler, "POST", baseURL+"/branch", `{"name":"feat/checked-out","checkout":true}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native:checkout\n" {
		t.Fatalf("checkout=true branch create dispatched to worker: %q", got)
	}

	// Promisor repo must stay host-owned (native).
	git("config", "remote.origin.promisor", "true")
	before = trace()
	status(t, call(t, f.app.handler, "POST", baseURL+"/branch", `{"name":"feat/promisor"}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native:branch\n" {
		t.Fatalf("promisor branch create dispatched to worker: %q", got)
	}
	git("config", "--unset", "remote.origin.promisor")

	// Lost worker acknowledgment consumes mutation (HTTP 502, single worker witness, ref present, no replay).
	write(dropAck, "1")
	before = trace()
	ambiguous := call(t, f.app.handler, "POST", baseURL+"/branch", `{"name":"feat/lost-ack"}`, editorToken, nil)
	status(t, ambiguous, http.StatusBadGateway)
	if got := strings.TrimPrefix(trace(), before); got != "worker:branch\n" ||
		git("rev-parse", "--verify", "refs/heads/feat/lost-ack") != c1 ||
		!strings.Contains(ambiguous.Body.String(), "Refresh repository status before retrying.") {
		t.Fatalf("lost ack did not preserve single applied ref write: trace=%q body=%s", got, ambiguous.Body.String())
	}
}
