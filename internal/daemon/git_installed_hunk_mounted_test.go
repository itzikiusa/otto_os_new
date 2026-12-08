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

func TestInstalledGitHunkMountedRoute(t *testing.T) {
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
	git("config", "user.name", "Hunk Fixture")
	git("config", "user.email", "hunk@example.invalid")
	write(filepath.Join(repo, "a.txt"), "1\n2\n3\n4\n5\n")
	git("add", "--all")
	git("commit", "-m", "c1")

	witness := filepath.Join(tmp, "witness")
	dropAck := filepath.Join(tmp, "drop-ack")
	shellWord := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	script := "#!/bin/sh\n" +
		"case \"$1\" in apply)\n" +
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
		opts.Environment = append(opts.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+packages, "OTTO_GIT_HUNK_PREVIEW_REPO="+repo)
	})
	ctx := context.Background()
	owner, ownerToken := seedAccount(t, f, "hunk-owner", false)
	editor, editorToken := seedAccount(t, f, "hunk-editor", false)
	viewer, viewerToken := seedAccount(t, f, "hunk-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "hunk-outsider", false)
	ungranted, ungrantedToken := seedAccount(t, f, "hunk-ungranted", false)
	for _, id := range []string{owner.ID, editor.ID, viewer.ID, outsider.ID} {
		if err := f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Git, Capability: access.Edit}}); err != nil {
			t.Fatal(err)
		}
	}
	wsRepo := workspaces.New(f.store)
	ws, err := wsRepo.Create(ctx, "Hunk workspace", repo, owner.ID)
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
	hunkURL := baseURL + "/stage-hunk"

	fetchHunk := func(target string) (string, string) {
		t.Helper()
		resp := call(t, f.app.handler, "GET", baseURL+"/diff?target="+target+"&path=a.txt", "", ownerToken, nil)
		status(t, resp, http.StatusOK)
		var diff struct {
			Files []struct {
				Fingerprint string `json:"fingerprint"`
				Hunks       []struct {
					Header string `json:"header"`
				} `json:"hunks"`
			} `json:"files"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &diff); err != nil {
			t.Fatal(err)
		}
		if len(diff.Files) != 1 || len(diff.Files[0].Hunks) == 0 {
			t.Fatalf("expected 1 file with >=1 hunk for %s, got %s", target, resp.Body.String())
		}
		return diff.Files[0].Fingerprint, diff.Files[0].Hunks[0].Header
	}
	hunkBody := func(op, fp, header string, confirm bool) string {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"path":        "a.txt",
			"hunk_index":  0,
			"hunk_header": header,
			"fingerprint": fp,
			"op":          op,
			"confirm":     confirm,
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	write(filepath.Join(repo, "a.txt"), "1\nTWO\n3\n4\n5\n")
	fp, hdr := fetchHunk("worktree")

	// Denied actors never reach Git.
	for _, tc := range []struct {
		token string
		code  int
	}{{"", 401}, {viewerToken, 403}, {outsiderToken, 403}, {ungrantedToken, 403}} {
		status(t, call(t, f.app.handler, "POST", hunkURL, hunkBody("stage", fp, hdr, false), tc.token, nil), tc.code)
	}
	if trace() != "" {
		t.Fatalf("denied hunk request reached Git: %q", trace())
	}

	// Owner stages hunk via worker.
	before := trace()
	status(t, call(t, f.app.handler, "POST", hunkURL, hunkBody("stage", fp, hdr, false), ownerToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "worker:apply\n" || git("diff", "--cached", "--name-only") != "a.txt" {
		t.Fatalf("stage_hunk did not use worker: trace=%q staged=%q", got, git("diff", "--cached", "--name-only"))
	}

	// Editor unstages hunk via worker.
	fp, hdr = fetchHunk("staged")
	before = trace()
	status(t, call(t, f.app.handler, "POST", hunkURL, hunkBody("unstage", fp, hdr, false), editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "worker:apply\n" || git("diff", "--cached", "--name-only") != "" {
		t.Fatalf("unstage_hunk did not use worker: trace=%q staged=%q", got, git("diff", "--cached", "--name-only"))
	}

	// Editor discards hunk via worker while host retains StashBackup custody.
	fp, hdr = fetchHunk("worktree")
	before = trace()
	disc := call(t, f.app.handler, "POST", hunkURL, hunkBody("discard", fp, hdr, true), editorToken, nil)
	status(t, disc, http.StatusOK)
	backupStash, _ := jsonBody(t, disc)["backup_stash"].(string)
	if got := strings.TrimPrefix(trace(), before); got != "worker:apply\n" || backupStash == "" || git("status", "--porcelain") != "" {
		t.Fatalf("discard_hunk mismatch: trace=%q backup=%q status=%q", got, backupStash, git("status", "--porcelain"))
	}

	// Promisor repo stays host-owned (native).
	write(filepath.Join(repo, "a.txt"), "1\nPROMISOR\n3\n4\n5\n")
	fp, hdr = fetchHunk("worktree")
	git("config", "remote.origin.promisor", "true")
	before = trace()
	status(t, call(t, f.app.handler, "POST", hunkURL, hunkBody("stage", fp, hdr, false), editorToken, nil), http.StatusOK)
	if got := strings.TrimPrefix(trace(), before); got != "native:apply\n" {
		t.Fatalf("promisor stage_hunk dispatched to worker: trace=%q", got)
	}
	git("config", "--unset", "remote.origin.promisor")

	// Lost worker acknowledgment consumes mutation (HTTP 502, single worker witness, unstage applied, no replay).
	fp, hdr = fetchHunk("staged")
	write(dropAck, "1")
	before = trace()
	ambiguous := call(t, f.app.handler, "POST", hunkURL, hunkBody("unstage", fp, hdr, false), editorToken, nil)
	status(t, ambiguous, http.StatusBadGateway)
	if got := strings.TrimPrefix(trace(), before); got != "worker:apply\n" ||
		git("diff", "--cached", "--name-only") != "" ||
		!strings.Contains(ambiguous.Body.String(), "Refresh repository status before retrying.") {
		t.Fatalf("lost ack did not preserve single applied hunk write: trace=%q staged=%q body=%s", got, git("diff", "--cached", "--name-only"), ambiguous.Body.String())
	}
}
