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

func TestInstalledGitUnstageMountedRoute(t *testing.T) {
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
		return string(out)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "main")
	git("config", "user.name", "WIP Fixture")
	git("config", "user.email", "wip@example.invalid")
	literal := filepath.Join(repo, "[literal].txt")
	write(literal, "original\n")
	write(filepath.Join(repo, "old path.txt"), "unchanged rename\n")
	git("add", "--all")
	git("commit", "-m", "WIP base")
	write(literal, "local change\n")
	git("mv", "--", "old path.txt", "renamed path.txt")
	git("add", "--all")

	witness := filepath.Join(tmp, "witness")
	dropAck := filepath.Join(tmp, "drop-ack")
	shellWord := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	script := "#!/bin/sh\n" +
		"case \"$1:$2\" in restore:--staged|--literal-pathspecs:restore)\n" +
		"  if [ \"$OTTO_GIT_IN_WORKER_GROUP\" = 1 ]; then path=worker; else path=native; fi\n" +
		"  printf '%s\\n' \"$path\" >> " + shellWord(witness) + "\n" +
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
		opts.Environment = append(opts.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+packages, "OTTO_GIT_UNSTAGE_PREVIEW_REPO="+repo)
	})
	ctx := context.Background()
	owner, ownerToken := seedAccount(t, f, "wip-owner", false)
	editor, editorToken := seedAccount(t, f, "wip-editor", false)
	viewer, viewerToken := seedAccount(t, f, "wip-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "wip-outsider", false)
	ungranted, ungrantedToken := seedAccount(t, f, "wip-ungranted", false)
	for _, id := range []string{owner.ID, editor.ID, viewer.ID, outsider.ID} {
		if err := f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Git, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	wsRepo := workspaces.New(f.store)
	ws, err := wsRepo.Create(ctx, "WIP workspace", repo, owner.ID)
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
	body := `{"paths":["[literal].txt","renamed path.txt"]}`
	initial := git("diff", "--cached", "--name-only")
	if initial == "" {
		t.Fatal("fixture has no staged changes")
	}
	for _, tc := range []struct {
		token string
		code  int
	}{{"", 401}, {viewerToken, 403}, {outsiderToken, 403}, {ungrantedToken, 403}} {
		status(t, call(t, f.app.handler, "POST", baseURL+"/unstage", body, tc.token, nil), tc.code)
	}
	if trace() != "" || git("diff", "--cached", "--name-only") != initial {
		t.Fatal("a denied request reached Git")
	}
	for _, actor := range []string{ownerToken, editorToken} {
		before := trace()
		response := call(t, f.app.handler, "POST", baseURL+"/unstage", body, actor, nil)
		status(t, response, http.StatusOK)
		if got := strings.TrimPrefix(trace(), before); got != "worker\n" || git("diff", "--cached", "--name-only") != "" {
			t.Fatalf("authorized request did not unstage via Go: %q", got)
		}
		file, err := os.ReadFile(literal)
		if err != nil || string(file) != "local change\n" {
			t.Fatalf("unstage changed local work: %q %v", file, err)
		}
		git("add", "--all")
	}

	// A promisor-configured repo must preserve the stock write path.
	git("config", "remote.origin.promisor", "true")
	before := trace()
	status(t, call(t, f.app.handler, "POST", baseURL+"/unstage", body, editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native\n" {
		t.Fatalf("promisor fallback dispatched to the worker: %q", got)
	}
	git("config", "--unset", "remote.origin.promisor")
	git("add", "--all")

	// Complete the write, then interrupt only the exact test worker before reply.
	// A fallback or retry would produce a second witness line.
	write(dropAck, "1")
	before = trace()
	ambiguous := call(t, f.app.handler, "POST", baseURL+"/unstage", body, editorToken, nil)
	status(t, ambiguous, http.StatusBadGateway)
	if got := strings.TrimPrefix(trace(), before); got != "worker\n" ||
		git("diff", "--cached", "--name-only") != "" ||
		!strings.Contains(ambiguous.Body.String(), "Refresh repository status before retrying.") {
		t.Fatalf("lost acknowledgment did not preserve the single applied write: %q %s", got, ambiguous.Body.String())
	}
	status(t, call(t, f.app.handler, "GET", baseURL+"/status?fresh=true", "", editorToken, nil), http.StatusOK)
}
