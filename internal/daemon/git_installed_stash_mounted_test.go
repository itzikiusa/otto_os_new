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

func TestInstalledGitStashMountedRoute(t *testing.T) {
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
	git("config", "user.name", "Stash Fixture")
	git("config", "user.email", "stash@example.invalid")
	write(filepath.Join(repo, "a.txt"), "base\n")
	git("add", "--all")
	git("commit", "-m", "c1")

	witness := filepath.Join(tmp, "witness")
	dropAck := filepath.Join(tmp, "drop-ack")
	shellWord := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	// Skip leading -c <kv> options so `git -c merge.conflictStyle=diff3 stash apply ...`
	// is witnessed accurately alongside `git stash push ...` and `git stash pop`.
	script := "#!/bin/sh\n" +
		"sub=\"\"; sub2=\"\"; skip=\"\"\n" +
		"for arg in \"$@\"; do\n" +
		"  if [ \"$skip\" = 1 ]; then skip=\"\"; continue; fi\n" +
		"  if [ -z \"$sub\" ]; then\n" +
		"    case \"$arg\" in -c) skip=1 ;; -*) ;; *) sub=\"$arg\" ;; esac\n" +
		"  elif [ -z \"$sub2\" ]; then\n" +
		"    sub2=\"$arg\"; break\n" +
		"  fi\n" +
		"done\n" +
		"if [ \"$sub\" = stash ]; then\n" +
		"  case \"$sub2\" in push|apply|pop)\n" +
		"    if [ \"$OTTO_GIT_IN_WORKER_GROUP\" = 1 ]; then path=worker; else path=native; fi\n" +
		"    printf '%s:stash:%s\\n' \"$path\" \"$sub2\" >> " + shellWord(witness) + "\n" +
		"    if [ \"$path\" = worker ] && [ -f " + shellWord(dropAck) + " ]; then\n" +
		"      " + shellWord(realGit) + " \"$@\" || exit $?\n" +
		"      kill -KILL \"$PPID\"\n" +
		"      exit 0\n" +
		"    fi;;\n" +
		"  esac\n" +
		"fi\n" +
		"exec " + shellWord(realGit) + " \"$@\"\n"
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
		opts.Environment = append(opts.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+packages, "OTTO_GIT_STASH_PREVIEW_REPO="+repo)
	})
	ctx := context.Background()
	owner, ownerToken := seedAccount(t, f, "stash-owner", false)
	editor, editorToken := seedAccount(t, f, "stash-editor", false)
	viewer, viewerToken := seedAccount(t, f, "stash-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "stash-outsider", false)
	ungranted, ungrantedToken := seedAccount(t, f, "stash-ungranted", false)
	for _, id := range []string{owner.ID, editor.ID, viewer.ID, outsider.ID} {
		if err := f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Git, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	wsRepo := workspaces.New(f.store)
	ws, err := wsRepo.Create(ctx, "Stash workspace", repo, owner.ID)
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
	url := "/api/v1/repos/" + id + "/stash"

	// Denied actors never reach Git.
	for _, tc := range []struct {
		token string
		code  int
	}{{"", 401}, {viewerToken, 403}, {outsiderToken, 403}, {ungrantedToken, 403}} {
		status(t, call(t, f.app.handler, "POST", url, `{"op":"save"}`, tc.token, nil), tc.code)
	}
	if trace() != "" {
		t.Fatalf("denied stash request reached Git: %q", trace())
	}

	// Clean tree stash save returns 400 from worker without falling back to stock.
	before := trace()
	emptyResp := call(t, f.app.handler, "POST", url, `{"op":"save"}`, ownerToken, nil)
	status(t, emptyResp, http.StatusBadRequest)
	if got := strings.TrimPrefix(trace(), before); got != "worker:stash:push\n" || !strings.Contains(emptyResp.Body.String(), "nothing to stash") {
		t.Fatalf("empty stash save mismatch: trace=%q body=%s", got, emptyResp.Body.String())
	}

	// Owner saves modified + untracked changes via worker.
	write(filepath.Join(repo, "a.txt"), "dirty\n")
	write(filepath.Join(repo, "u.txt"), "untracked\n")
	before = trace()
	status(t, call(t, f.app.handler, "POST", url, `{"op":"save"}`, ownerToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "worker:stash:push\n" || git("status", "--porcelain") != "" {
		t.Fatalf("owner stash save did not use worker: trace=%q status=%q", got, git("status", "--porcelain"))
	}
	stashSHA := strings.Fields(git("stash", "list", "--format=%H"))[0]

	// Editor applies verified stash SHA via worker.
	before = trace()
	status(t, call(t, f.app.handler, "POST", url, `{"op":"apply","sha":"`+stashSHA+`"}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "worker:stash:apply\n" {
		t.Fatalf("editor stash apply did not use worker: trace=%q", got)
	}
	git("checkout", "--", "a.txt")
	if err := os.Remove(filepath.Join(repo, "u.txt")); err != nil {
		t.Fatal(err)
	}

	// Ordinary top-pop stays host-owned (native).
	before = trace()
	status(t, call(t, f.app.handler, "POST", url, `{"op":"pop"}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native:stash:pop\n" {
		t.Fatalf("stash pop dispatched to worker: trace=%q", got)
	}

	// Promisor repo stays host-owned (native).
	git("config", "remote.origin.promisor", "true")
	before = trace()
	status(t, call(t, f.app.handler, "POST", url, `{"op":"save"}`, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native:stash:push\n" {
		t.Fatalf("promisor stash save dispatched to worker: trace=%q", got)
	}
	git("config", "--unset", "remote.origin.promisor")

	// Lost worker acknowledgment consumes mutation (HTTP 502, single worker witness, stash created, no replay).
	write(filepath.Join(repo, "a.txt"), "lost-ack\n")
	beforeStashes := len(strings.Fields(git("stash", "list", "--format=%H")))
	write(dropAck, "1")
	before = trace()
	ambiguous := call(t, f.app.handler, "POST", url, `{"op":"save"}`, editorToken, nil)
	status(t, ambiguous, http.StatusBadGateway)
	afterStashes := len(strings.Fields(git("stash", "list", "--format=%H")))
	if got := strings.TrimPrefix(trace(), before); got != "worker:stash:push\n" ||
		afterStashes != beforeStashes+1 ||
		!strings.Contains(ambiguous.Body.String(), "Refresh repository status before retrying.") {
		t.Fatalf("lost ack did not preserve single applied stash save: trace=%q before=%d after=%d body=%s", got, beforeStashes, afterStashes, ambiguous.Body.String())
	}
}
