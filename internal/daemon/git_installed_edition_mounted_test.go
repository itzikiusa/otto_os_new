//go:build (darwin || linux) && otto_git_plugin_only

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
	"otto/internal/workspaces"
)

func TestPluginOnlyGitSavedRepoReadsMountActualWorker(t *testing.T) {
	donor := os.Getenv("OTTO_TEST_GIT_HISTORY_ACTIVE_ROOT")
	if donor == "" {
		t.Skip("pass the sealed, private Git rc.6 activation root")
	}
	const (
		selectorPin = "db6148cae84ad14898be6dd735bd1d7222963e337df58d839d9124aeb7e53232"
		workerPin   = "c2346e652bb152e38beb6affa5526e51f5d02cfeeeeeb8ae1388e074431ea62c"
	)
	selector, err := os.ReadFile(filepath.Join(donor, "git", "active.json"))
	if err != nil || sha256HexBytes(selector) != selectorPin {
		t.Fatal("unexpected RC6 selector", err)
	}
	pkg, ok := spa.NewFirstPartyPluginUI(donor).ResolveActive("git")
	if !ok || pkg.Version != "v0.9.6-rc.6" || pkg.Worker.SHA256 != workerPin {
		t.Fatal("unexpected RC6 worker")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	packages := filepath.Join(root, "active")
	if err := os.CopyFS(filepath.Join(packages, "git"), os.DirFS(filepath.Join(donor, "git"))); err != nil {
		t.Fatal(err)
	}
	repo, bin, home := filepath.Join(root, "repo"), filepath.Join(root, "bin"), filepath.Join(root, "home")
	for _, path := range []string{repo, bin, home} {
		if err := os.Mkdir(path, 0700); err != nil {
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
	cmd := exec.Command(realGit, "init", "-b", "main")
	cmd.Dir = repo
	gitcmd.Harden(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(repo, "literal [file].txt"), []byte("untracked\n"), 0600); err != nil {
		t.Fatal(err)
	}
	witness, decline := filepath.Join(root, "worker-witness"), filepath.Join(root, "decline")
	shellWord := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = status ]; then\n" +
		"  printf '%s\\n' \"${OTTO_GIT_IN_WORKER_GROUP:-stock}\" >> " + shellWord(witness) + "\n" +
		"  if [ -f " + shellWord(decline) + " ]; then exit 70; fi\n" +
		"fi\nexec " + shellWord(realGit) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	f, _ := integratedExistingRelease(t, home, func(o *BootOptions) {
		o.Environment = append(o.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+packages)
	})
	ctx := context.Background()
	owner, ownerToken := seedAccount(t, f, "installed-git-owner", false)
	viewer, viewerToken := seedAccount(t, f, "installed-git-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "installed-git-outsider", false)
	ungranted, ungrantedToken := seedAccount(t, f, "installed-git-ungranted", false)
	for _, id := range []string{owner.ID, viewer.ID, outsider.ID} {
		if err := f.app.grants.SetGrants(ctx, id, []access.Grant{{Feature: access.Git, Capability: access.View}}); err != nil {
			t.Fatal(err)
		}
	}
	wsRepo := workspaces.New(f.store)
	ws, err := wsRepo.Create(ctx, "Installed Git fixture", root, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{viewer.ID, ungranted.ID} {
		if err := wsRepo.SetMember(ctx, ws.ID, id, workspaces.Viewer); err != nil {
			t.Fatal(err)
		}
	}
	const (
		repoID = "saved-git"
		stamp  = "2026-12-06T00:00:00.000Z"
		remote = "https://github.example.invalid/org/project.git"
	)
	for _, row := range []struct{ id, name, path string }{
		{repoID, "Local fixture", repo},
		{"missing-path", "Missing fixture", filepath.Join(root, "missing")},
	} {
		if _, err := f.store.Writer.ExecContext(ctx, `INSERT INTO repos (id,workspace_id,name,path,remote_url,provider,created_at) VALUES (?,?,?,?,?,?,?)`,
			row.id, ws.ID, row.name, row.path, remote, "github", stamp); err != nil {
			t.Fatal(err)
		}
	}
	trace := func() string {
		t.Helper()
		got, err := os.ReadFile(witness)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(got)
	}
	list := "/api/v1/git/repos"
	workspace := "/api/v1/workspaces/" + ws.ID + "/repos"
	route := "/api/v1/repos/" + repoID + "/status"
	for _, path := range []string{list, workspace} {
		res := call(t, f.app.handler, http.MethodGet, path, "", viewerToken, nil)
		status(t, res, http.StatusOK)
		var rows []map[string]any
		if err := json.Unmarshal(res.Body.Bytes(), &rows); err != nil || len(rows) != 1 {
			t.Fatalf("saved list %s: %s, %v", path, res.Body, err)
		}
		want := map[string]any{"id": repoID, "workspace_id": ws.ID, "name": "Local fixture", "path": repo, "remote_url": remote,
			"provider": "github", "git_account_id": nil, "created_at": "2026-12-06T00:00:00Z", "forge": "github"}
		for key, value := range want {
			if got, ok := rows[0][key]; !ok || got != value {
				t.Fatalf("saved list %s field %s = %v, want %v", path, key, got, value)
			}
		}
	}
	for _, tc := range []struct {
		path, token string
		code        int
	}{
		{route, "", http.StatusUnauthorized},
		{route, outsiderToken, http.StatusForbidden},
		{route, ungrantedToken, http.StatusForbidden},
		{workspace, outsiderToken, http.StatusForbidden},
		{"/api/v1/repos/unknown/status", ownerToken, http.StatusNotFound},
		{"/api/v1/repos/missing-path/status", ownerToken, http.StatusNotFound},
		{route + "?fresh=yes", ownerToken, http.StatusBadRequest},
	} {
		status(t, call(t, f.app.handler, http.MethodGet, tc.path, "", tc.token, nil), tc.code)
	}
	if got := trace(); got != "" {
		t.Fatalf("list, rejected or missing path launched Git: %q", got)
	}
	for _, token := range []string{ownerToken, viewerToken} {
		res := call(t, f.app.handler, http.MethodGet, route+"?fresh=true", "", token, nil)
		status(t, res, http.StatusOK)
		if got := res.Body.String(); got != `{"branch":"main","upstream":null,"ahead":0,"behind":0,"changes":[{"path":"literal [file].txt","orig_path":null,"kind":"untracked","staged":false,"unstaged":true}]}` {
			t.Fatalf("unexpected installed status %s", got)
		}
	}
	if got := trace(); got != "1\n1\n" {
		t.Fatalf("wanted exactly one actual worker per request, got %q", got)
	}
	if err := os.WriteFile(decline, nil, 0600); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, http.MethodGet, route, "", ownerToken, nil), http.StatusServiceUnavailable)
	if got := trace(); got != "1\n1\n1\n" {
		t.Fatalf("declined worker replayed stock Git: %q", got)
	}
	head := call(t, f.app.handler, http.MethodHead, list, "", ownerToken, nil)
	status(t, head, http.StatusOK)
	if head.Body.Len() != 0 {
		t.Fatal("HEAD sent a response body")
	}
	status(t, call(t, f.app.handler, http.MethodPost, "/api/v1/repos/"+repoID+"/stage", "{}", viewerToken, nil), http.StatusServiceUnavailable)
	active := filepath.Join(packages, "git", "active.json")
	if err := os.Rename(active, active+".retired"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{route, list, workspace} {
		status(t, call(t, f.app.handler, http.MethodGet, path, "", ownerToken, nil), http.StatusServiceUnavailable)
	}
	if got := trace(); got != "1\n1\n1\n" {
		t.Fatalf("retired package launched Git: %q", got)
	}
	if _, err := f.store.Writer.ExecContext(ctx, `DELETE FROM repos WHERE id=?`, repoID); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(active+".retired", active); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, http.MethodGet, route, "", ownerToken, nil), http.StatusNotFound)
	if got := trace(); got != "1\n1\n1\n" {
		t.Fatalf("deleted saved row launched Git: %q", got)
	}
}
