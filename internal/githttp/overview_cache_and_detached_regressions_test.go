package githttp

import (
	"encoding/json"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestStatusCacheGenerationPreventsStaleOverlappingGETPublication(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	if err := os.WriteFile(filepath.Join(f.root, "f.txt"), []byte("v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "f.txt")
	fixtureGit(t, f.root, "commit", "-m", "base")
	if err := os.WriteFile(filepath.Join(f.root, "f.txt"), []byte("v2\n"), 0600); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status", "", "")
	}()
	var stageCode int
	go func() {
		defer wg.Done()
		res := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/stage", `{"paths":["f.txt"]}`, "")
		stageCode = res.Code
	}()
	wg.Wait()
	if stageCode != 200 {
		t.Fatalf("stage=%d", stageCode)
	}

	after := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status", "", "")
	if after.Code != 200 {
		t.Fatalf("after status=%d %s", after.Code, after.Body.String())
	}
	var st gitservice.RepoStatus
	if err := json.Unmarshal(after.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	foundStaged := false
	for _, ch := range st.Changes {
		if ch.Path == "f.txt" && ch.Staged {
			foundStaged = true
		}
	}
	if !foundStaged {
		t.Fatalf("stale pre-stage status published after overlapping write: %+v", st.Changes)
	}
}

func TestOverviewCompositeExactWorktreeTagAndStashDTOs(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)

	if err := os.WriteFile(filepath.Join(f.root, "seed.txt"), []byte("seed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "seed.txt")
	fixtureGit(t, f.root, "commit", "-m", "base commit")
	fixtureGit(t, f.root, "tag", "-a", "v2.0.0", "-m", "release v2")

	wt := filepath.Join(t.TempDir(), "wt-dto")
	fixtureGit(t, f.root, "worktree", "add", "-b", "wt-branch", wt, "main")

	if err := os.WriteFile(filepath.Join(f.root, "seed.txt"), []byte("stashed-change\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "stash", "push", "-m", "dto-stash-msg")

	res := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/overview", "", "")
	if res.Code != 200 {
		t.Fatalf("overview=%d %s", res.Code, res.Body.String())
	}
	var ov struct {
		Status     gitservice.RepoStatus      `json:"status"`
		Refs       *gitservice.RefsResponse   `json:"refs"`
		Stashes    []gitservice.StashInfo     `json:"stashes"`
		Worktrees  []gitservice.WorktreeInfo  `json:"worktrees"`
		Submodules []gitservice.SubmoduleInfo `json:"submodules"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if ov.Status.Branch != "main" {
		t.Fatalf("status branch=%q", ov.Status.Branch)
	}
	if ov.Refs == nil || len(ov.Refs.Tags) != 1 || ov.Refs.Tags[0].Name != "v2.0.0" || len(ov.Refs.Tags[0].SHA) != 40 {
		t.Fatalf("unexpected tag DTO: %+v", ov.Refs)
	}
	if len(ov.Stashes) != 1 || !strings.Contains(ov.Stashes[0].Message, "dto-stash-msg") || ov.Stashes[0].SHA == "" || ov.Stashes[0].Ref != "stash@{0}" {
		t.Fatalf("unexpected stash DTO: %+v", ov.Stashes)
	}
	foundLinked := false
	for _, row := range ov.Worktrees {
		if !row.IsMain && row.Branch != nil && *row.Branch == "wt-branch" && row.Head != "" {
			foundLinked = true
		}
	}
	if !foundLinked {
		t.Fatalf("expected linked worktree DTO in overview: %+v", ov.Worktrees)
	}
}

func TestDetachedHEADAnnotatedTagAndHistoryNormalRoute(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)

	if err := os.WriteFile(filepath.Join(f.root, "a.txt"), []byte("one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "a.txt")
	fixtureGit(t, f.root, "commit", "-m", "commit-one")
	fixtureGit(t, f.root, "tag", "-a", "v1.0.0", "-m", "annotated-v1")

	if err := os.WriteFile(filepath.Join(f.root, "a.txt"), []byte("two\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "a.txt")
	fixtureGit(t, f.root, "commit", "-m", "commit-two")
	fixtureGit(t, f.root, "checkout", "--detach", "v1.0.0")

	stRes := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status", "", "")
	if stRes.Code != 200 {
		t.Fatalf("detached status=%d %s", stRes.Code, stRes.Body.String())
	}
	var st gitservice.RepoStatus
	if err := json.Unmarshal(stRes.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Branch != "(detached)" {
		t.Fatalf("expected detached branch, got %q", st.Branch)
	}

	refsRes := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/refs", "", "")
	if refsRes.Code != 200 {
		t.Fatalf("detached refs=%d %s", refsRes.Code, refsRes.Body.String())
	}
	var refs gitservice.RefsResponse
	if err := json.Unmarshal(refsRes.Body.Bytes(), &refs); err != nil {
		t.Fatal(err)
	}
	if len(refs.Tags) != 1 || refs.Tags[0].Name != "v1.0.0" || len(refs.Tags[0].SHA) != 40 {
		t.Fatalf("unexpected detached tags: %+v", refs.Tags)
	}

	logRes := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/log?limit=10", "", "")
	if logRes.Code != 200 {
		t.Fatalf("detached log=%d %s", logRes.Code, logRes.Body.String())
	}
	if !strings.Contains(logRes.Body.String(), "commit-one") {
		t.Fatalf("detached log missing commit-one: %s", logRes.Body.String())
	}
}
