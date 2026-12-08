//go:build runwithotto_runtime && runwithotto_publication && (darwin || linux) && !otto_git_plugin_only

package runwithotto

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/secrets"
)

// The actual shipped GitLab client sends to an owned peer only. Git's origin
// URL identifies that forge; its private pushurl is a throwaway bare repository.
func TestSourceRunPublishesProvenObjectOnceThroughActualBoundProvider(t *testing.T) {
	s, db, run, pack := runFixture(t)
	ctx := context.Background()
	root := runGitRepo(t)
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(key, "")
	}
	runWrite(t, root, "app.txt", "base\n")
	runGit(t, root, "add", "app.txt")
	runGit(t, root, "commit", "-qm", "base")
	base := runGit(t, root, "rev-parse", "HEAD")
	runWrite(t, root, "app.txt", "reviewed\n")
	runGit(t, root, "commit", "-qam", "reviewed")
	head := runGit(t, root, "rev-parse", "HEAD")
	branch := runGit(t, root, "branch", "--show-current")
	bare := filepath.Join(t.TempDir(), "remote.git")
	runGit(t, root, "init", "--bare", "-q", bare)
	remoteURL := "https://gitlab.private.invalid/team/repo.git"
	providerKind := "gitlab"
	runGit(t, root, "remote", "add", "origin", remoteURL)
	runGit(t, root, "config", "remote.origin.pushurl", bare)
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	defer finish()
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.EscapedPath() != "/api/v4/projects/team%2Frepo/merge_requests" || r.Header.Get("PRIVATE-TOKEN") != "synthetic-private-token" {
			t.Error("wrong actual provider request shape")
			http.Error(w, "fixture rejected", 400)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "bad fixture body", 400)
			return
		}
		if body["source_branch"] != branch || body["title"] != "Reviewed fixture" || body["target_branch"] != "main" {
			t.Error("source draft body differs")
			http.Error(w, "bad fixture fields", 400)
			return
		}
		close(entered)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"iid":9,"title":"Reviewed fixture","state":"opened","source_branch":"` + branch + `","target_branch":"main","web_url":"https://gitlab.private.invalid/team/repo/-/merge_requests/9","updated_at":"2026-10-24T00:00:00Z"}`))
	}))
	defer func() { finish(); peer.Close() }()
	api := peer.URL
	credentials := s.o.Secrets.(*secrets.FileStore)
	if err := credentials.Put("fixture-token", "synthetic-private-token"); err != nil {
		t.Fatal(err)
	}
	owner, err := identity.New(db).CreateFirstRoot(ctx, "publication-fixture", "", "Fixture")
	if err != nil {
		t.Fatal(err)
	}
	account, err := s.gitStore.CreateAccount(ctx, gitservice.NewAccount{UserID: owner.ID, Provider: providerKind, Label: "private fixture", Username: "fixture", TokenRef: "fixture-token", APIBaseURL: &api})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := s.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: run.WorkspaceID, Name: "bound fixture", Path: root, RemoteURL: &remoteURL, Provider: &providerKind, GitAccountID: &account.ID})
	if err != nil {
		t.Fatal(err)
	}
	draftRaw, _ := json.Marshal(map[string]string{"title": "Reviewed fixture", "description": "Owned private peer only", "source_branch": branch, "target_branch": "main"})
	draft := string(draftRaw)
	if err = s.repo.SetFields(ctx, run.ID, Patch{RepoID: &repo.ID, WorktreePath: &root, Branch: &branch, PRDraftJSON: &draft}); err != nil {
		t.Fatal(err)
	}
	if err = s.o.Proof.Repository().Waive(ctx, pack.ID, "root", "Explicit fixture waiver"); err != nil {
		t.Fatal(err)
	}
	git := s.git(root)
	defer git.Close()
	if _, err = s.o.Proof.AssembleDiff(ctx, pack, git, &base); err != nil {
		t.Fatal(err)
	}
	type answer struct {
		pr  gitservice.PrSummary
		err error
	}
	done := make(chan answer, 1)
	go func() { pr, err := s.OpenPR(ctx, run.ID); done <- answer{pr, err} }()
	select {
	case <-entered:
	case a := <-done:
		t.Fatal("publication failed before private provider", a.err)
	case <-time.After(10 * time.Second):
		t.Fatal("provider not reached")
	}
	if got := runGit(t, root, "--git-dir", bare, "rev-parse", "refs/heads/"+branch); got != head {
		t.Fatal("provider reached before proven object pushed", got, head)
	}
	_, err = s.OpenPR(ctx, run.ID)
	runKind(t, err, core.Conflict)
	if calls.Load() != 1 {
		t.Fatal("duplicate publication request", calls.Load())
	}
	finish()
	var actual answer
	select {
	case actual = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("provider operation failed to finish")
	}
	if actual.err != nil || actual.pr.Number != 9 || actual.pr.URL != "https://gitlab.private.invalid/team/repo/-/merge_requests/9" {
		t.Fatal("actual private provider result", actual.pr, actual.err)
	}
	fresh, err := s.repo.Get(ctx, run.ID)
	if err != nil || fresh.PRURL == nil || *fresh.PRURL != actual.pr.URL {
		t.Fatal("actual PR URL not persisted", err)
	}
	var notes int
	if err = db.Reader.QueryRow(`SELECT count(*) FROM otto_run_events WHERE run_id=? AND kind='note' AND message=?`, run.ID, "PR opened: "+actual.pr.URL).Scan(&notes); err != nil || notes != 1 {
		t.Fatal("actual note missing", notes, err)
	}
	_, err = s.OpenPR(ctx, run.ID)
	runKind(t, err, core.Conflict)
	if calls.Load() != 1 {
		t.Fatal("persisted PR opened twice", calls.Load())
	}
}
