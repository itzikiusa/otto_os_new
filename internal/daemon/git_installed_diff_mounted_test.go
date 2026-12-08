//go:build (darwin || linux) && !otto_git_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestInstalledGitDiffMountedRoute(t *testing.T) {
	donor := os.Getenv("OTTO_TEST_GIT_HISTORY_ACTIVE_ROOT")
	if donor == "" {
		t.Skip("supply the private verified Git rc.6 activation root")
	}
	const (
		selectorPin = "db6148cae84ad14898be6dd735bd1d7222963e337df58d839d9124aeb7e53232"
		workerPin   = "c2346e652bb152e38beb6affa5526e51f5d02cfeeeeeb8ae1388e074431ea62c"
	)
	selector, err := os.ReadFile(filepath.Join(donor, "git", "active.json"))
	if err != nil || sha256HexBytes(selector) != selectorPin {
		t.Fatal("fixture requires the exact Git rc.6 active selector", err)
	}
	pkg, ok := spa.NewFirstPartyPluginUI(donor).ResolveActive("git")
	if !ok || pkg.Version != "v0.9.6-rc.6" || pkg.Worker.SHA256 != workerPin {
		t.Fatal("fixture requires the exact verified Git rc.6 worker")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	packages := filepath.Join(root, "active")
	if err := os.CopyFS(filepath.Join(packages, "git"), os.DirFS(filepath.Join(donor, "git"))); err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(packages, "git", "active.json")
	retired := active + ".retired"
	fixture := filepath.Join(root, "repo")
	bin := filepath.Join(root, "bin")
	home := filepath.Join(root, "home")
	for _, dir := range []string{fixture, bin, home} {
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
		cmd.Dir = fixture
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("config", "user.name", "Diff Fixture")
	git("config", "user.email", "diff@example.invalid")
	if err := os.WriteFile(filepath.Join(fixture, "a.txt"), []byte("one\ntwo\nthree\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--all")
	git("commit", "-m", "c1")
	c1 := git("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(fixture, "a.txt"), []byte("one\ncommitted\nthree\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--all")
	git("commit", "-m", "c2")
	c2 := git("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(fixture, "a.txt"), []byte("one\nstaged\nthree\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "a.txt")
	if err := os.WriteFile(filepath.Join(fixture, "a.txt"), []byte("one\nworktree\nthree\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixture, "u.txt"), []byte("untracked\n"), 0600); err != nil {
		t.Fatal(err)
	}

	witness := filepath.Join(root, "diff-witness")
	reject := filepath.Join(root, "decline")
	retire := filepath.Join(root, "retire")
	shellWord := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	script := "#!/bin/sh\n" +
		"sub=\"\"; skip=\"\"\n" +
		"for arg in \"$@\"; do\n" +
		"  if [ \"$skip\" = 1 ]; then skip=\"\"; continue; fi\n" +
		"  case \"$arg\" in -c) skip=1 ;; -*) ;; *) sub=\"$arg\"; break ;; esac\n" +
		"done\n" +
		"case \"$sub\" in diff|show)\n" +
		"  if [ \"$OTTO_GIT_IN_WORKER_GROUP\" = 1 ]; then path=worker; else path=native; fi\n" +
		"  printf '%s\\n' \"$path\" >> " + shellWord(witness) + "\n" +
		"  ;;\nesac\n" +
		"if [ \"$OTTO_GIT_IN_WORKER_GROUP\" = 1 ]; then\n" +
		"  if [ -f " + shellWord(retire) + " ]; then /bin/mv " + shellWord(active) + " " + shellWord(retired) + " || exit 71; exit 0; fi\n" +
		"  if [ -f " + shellWord(reject) + " ]; then exit 70; fi\n" +
		"fi\nexec " + shellWord(realGit) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	readWitness := func() string {
		t.Helper()
		raw, err := os.ReadFile(witness)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(raw)
	}
	type app struct {
		http.Handler
		id, reader, outsider string
	}
	mount := func(enabled bool) app {
		t.Helper()
		f := integrated(t, func(_ *state.Store, o *BootOptions) {
			o.Environment = append(o.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+packages)
			if enabled {
				o.Environment = append(o.Environment, "OTTO_GIT_DIFF_PREVIEW_REPO="+fixture)
			}
		})
		owner, token := seedAccount(t, f, "diff-owner", true)
		viewer, viewToken := seedAccount(t, f, "diff-viewer", false)
		outsider, stranger := seedAccount(t, f, "diff-outsider", false)
		for _, u := range []string{viewer.ID, outsider.ID} {
			if err := f.app.grants.SetGrants(context.Background(), u, []access.Grant{{Feature: access.Git, Capability: access.View}}); err != nil {
				t.Fatal(err)
			}
		}
		workspacesRepo := workspaces.New(f.store)
		ws, err := workspacesRepo.Create(context.Background(), "Diff workspace", fixture, owner.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := workspacesRepo.SetMember(context.Background(), ws.ID, viewer.ID, workspaces.Viewer); err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(map[string]string{"path": fixture})
		registered := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/repos", string(body), token, nil)
		status(t, registered, http.StatusOK)
		repo, ok := jsonBody(t, registered)["id"].(string)
		if !ok || repo == "" {
			t.Fatal(registered.Body.String())
		}
		return app{f.app.handler, repo, viewToken, stranger}
	}
	native, selected := mount(false), mount(true)
	query := func(a app, suffix, token string) *httptest.ResponseRecorder {
		t.Helper()
		return call(t, a.Handler, "GET", "/api/v1/repos/"+a.id+"/diff"+suffix, "", token, nil)
	}
	compare := func(suffix, wantNative, wantSelected string) string {
		t.Helper()
		before := readWitness()
		n := query(native, suffix, native.reader)
		afterNative := readWitness()
		if got := strings.TrimPrefix(afterNative, before); got != wantNative {
			t.Fatalf("%s unselected route diff trace = %q, wanted %q", suffix, got, wantNative)
		}
		s := query(selected, suffix, selected.reader)
		status(t, n, http.StatusOK)
		status(t, s, http.StatusOK)
		if n.Body.String() != s.Body.String() {
			t.Fatalf("%s native %s selected %s", suffix, n.Body.String(), s.Body.String())
		}
		if got := strings.TrimPrefix(readWitness(), afterNative); got != wantSelected {
			t.Fatalf("%s selected route diff trace = %q, wanted %q", suffix, got, wantSelected)
		}
		return s.Body.String()
	}

	wt := compare("?target=worktree&path=a.txt", "native\n", "worker\n")
	if !strings.Contains(wt, "worktree") {
		t.Fatal(wt)
	}
	compare("?target=staged&path=a.txt&full=true", "native\n", "worker\n")
	compare("?target=staged&summary=true", "native\n", "worker\n")
	compare("?target="+url.QueryEscape("commit:"+c2)+"&summary=true", "native\n", "worker\n")
	compare("?target="+url.QueryEscape("range:"+c1+".."+c2)+"&summary=true", "native\n", "worker\n")
	// Non-summary working/commit/range stay host-owned for exact fingerprint & untracked parity.
	compare("?target=working", "native\nnative\n", "native\nnative\n")
	compare("?target="+url.QueryEscape("commit:"+c2), "native\n", "native\n")

	// Denied requests never launch worker.
	before := readWitness()
	for _, tc := range []struct {
		token string
		code  int
	}{{"", 401}, {selected.outsider, 403}} {
		status(t, query(selected, "?target=worktree&path=a.txt", tc.token), tc.code)
	}
	if before != readWitness() {
		t.Fatal("denied requests launched the worker")
	}

	// Worker decline falls back to native with identical DTO.
	if err := os.WriteFile(reject, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if compare("?target=worktree&path=a.txt", "native\n", "worker\nnative\n") != wt {
		t.Fatal("worker decline changed native fallback DTO")
	}

	// Mid-flight retirement discards worker reply and falls back to native.
	if err := os.WriteFile(retire, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if compare("?target=worktree&path=a.txt", "native\n", "worker\nnative\n") != wt {
		t.Fatal("retiring the executing selection changed the native response")
	}
	if _, err := os.Stat(active); !os.IsNotExist(err) {
		t.Fatalf("worker did not withdraw the private selection: %v", err)
	}
	compare("?target=worktree&path=a.txt", "native\n", "native\n")
	if err := os.Rename(retired, active); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{retire, reject} {
		if err := os.Remove(flag); err != nil {
			t.Fatal(err)
		}
	}
	compare("?target=worktree&path=a.txt", "native\n", "worker\n")
}
