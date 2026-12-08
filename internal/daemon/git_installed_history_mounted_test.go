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

func TestInstalledGitHistoryMountedRoute(t *testing.T) {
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
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command(realGit, args...)
		gitcmd.Harden(cmd)
		cmd.Dir = fixture
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-b", "main")
	git("config", "user.name", "History Fixture")
	git("config", "user.email", "history@example.invalid")
	git("config", "core.abbrev", "12")
	oldPath, newPath := "before.txt", "after [literal].txt"
	if err := os.WriteFile(filepath.Join(fixture, oldPath), []byte("one\ntwo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", oldPath)
	git("commit", "-m", "Fixture: introduce native graph")
	git("mv", "--", oldPath, newPath)
	git("commit", "-m", "Fixture: revise native graph")
	git("tag", "a-release")
	git("branch", "z-branch", "HEAD")
	if err := os.WriteFile(filepath.Join(fixture, "another"), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "another")
	git("commit", "-m", "Outside the search")

	witness := filepath.Join(root, "worker-witness")
	reject := filepath.Join(root, "decline")
	retire := filepath.Join(root, "retire")
	shellWord := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	script := "#!/bin/sh\n" +
		"if [ \"$OTTO_GIT_IN_WORKER_GROUP\" = 1 ]; then\n" +
		"  printf '%s\\n' \"$*\" >> " + shellWord(witness) + "\n" +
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
				o.Environment = append(o.Environment, "OTTO_GIT_HISTORY_PREVIEW_REPO="+fixture)
			}
		})
		owner, token := seedAccount(t, f, "history-owner", true)
		viewer, viewToken := seedAccount(t, f, "history-viewer", false)
		outsider, stranger := seedAccount(t, f, "history-outsider", false)
		for _, u := range []string{viewer.ID, outsider.ID} {
			if err := f.app.grants.SetGrants(context.Background(), u, []access.Grant{{Feature: access.Git, Capability: access.View}}); err != nil {
				t.Fatal(err)
			}
		}
		workspacesRepo := workspaces.New(f.store)
		ws, err := workspacesRepo.Create(context.Background(), "History workspace", fixture, owner.ID)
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
		return call(t, a.Handler, "GET", "/api/v1/repos/"+a.id+"/log"+suffix, "", token, nil)
	}
	compare := func(suffix string, worker bool) string {
		t.Helper()
		before := readWitness()
		n := query(native, suffix, native.reader)
		if readWitness() != before {
			t.Fatal("unselected route invoked installed worker")
		}
		s := query(selected, suffix, selected.reader)
		status(t, n, http.StatusOK)
		status(t, s, http.StatusOK)
		if n.Body.String() != s.Body.String() {
			t.Fatalf("%s native %s selected %s", suffix, n.Body.String(), s.Body.String())
		}
		if (readWitness() != before) != worker {
			t.Fatalf("%s installed execution = %t, wanted %t", suffix, readWitness() != before, worker)
		}
		return s.Body.String()
	}
	search := "?all=true&limit=200&grep=" + url.QueryEscape("Fixture:")
	n := compare(search, true)
	if !strings.Contains(n, "Fixture: introduce native graph") || !strings.Contains(n, "Fixture: revise native graph") {
		t.Fatal(n)
	}
	var commits []struct {
		ShortSHA string `json:"short_sha"`
	}
	if err := json.Unmarshal([]byte(n), &commits); err != nil || len(commits) != 2 ||
		len(commits[0].ShortSHA) != 12 || len(commits[1].ShortSHA) != 12 {
		t.Fatalf("filtered history must keep stock Git's configured abbreviation: %s", n)
	}
	compare(search+"&skip=1&author=History", true)
	follow := "?all=true&limit=200&skip=0&follow=true&path=" + url.QueryEscape(newPath)
	history := compare(follow, true)
	if !strings.Contains(history, "Fixture: introduce native graph") || !strings.Contains(history, "Fixture: revise native graph") || strings.Contains(history, "Outside the search") {
		t.Fatal(history)
	}
	compare(strings.Replace(follow, "skip=0", "skip=1", 1), true)
	if !strings.Contains(readWitness(), "--follow -- "+newPath) {
		t.Fatal("installed File History did not pass the literal rename-follow path to Git")
	}
	compare("?all=true&limit=200&skip=0", false)
	before := readWitness()
	for _, tc := range []struct {
		token string
		code  int
	}{{"", 401}, {selected.outsider, 403}} {
		status(t, query(selected, search, tc.token), tc.code)
	}
	if before != readWitness() {
		t.Fatal("denied requests launched the worker")
	}
	if err := os.WriteFile(reject, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if compare(search, true) != n {
		t.Fatal("worker decline changed native fallback DTO")
	}
	if err := os.WriteFile(retire, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// The worker gets valid empty Git stdout after its selected package is
	// withdrawn. Accepting that framed success would lose the two saved commits.
	if compare(search, true) != n {
		t.Fatal("retiring the executing selection changed the native response")
	}
	if _, err := os.Stat(active); !os.IsNotExist(err) {
		t.Fatalf("worker did not withdraw the private selection: %v", err)
	}
	compare(search, false)
	if err := os.Rename(retired, active); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{retire, reject} {
		if err := os.Remove(flag); err != nil {
			t.Fatal(err)
		}
	}
	compare(search, true)
}
