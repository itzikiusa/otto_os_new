package githttp

import (
	"encoding/json"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"testing"
)

func TestStashDetailTrackedAndUntrackedNormalRoute(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)

	if err := os.WriteFile(filepath.Join(f.root, "tracked.txt"), []byte("line1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "tracked.txt")
	fixtureGit(t, f.root, "commit", "-m", "base")

	if err := os.WriteFile(filepath.Join(f.root, "tracked.txt"), []byte("line1\nline2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "new_untracked.txt"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "stash", "push", "--include-untracked", "-m", "wip-detail")

	listRes := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/stashes", "", "")
	if listRes.Code != 200 {
		t.Fatalf("stashes=%d %s", listRes.Code, listRes.Body.String())
	}
	var stashes []gitservice.StashInfo
	if err := json.Unmarshal(listRes.Body.Bytes(), &stashes); err != nil || len(stashes) != 1 {
		t.Fatalf("unexpected stashes=%+v err=%v", stashes, err)
	}

	res := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/stashes/"+stashes[0].SHA, "", "")
	if res.Code != 200 {
		t.Fatalf("stash detail=%d %s", res.Code, res.Body.String())
	}
	var detail gitservice.StashDetail
	if err := json.Unmarshal(res.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.SHA != stashes[0].SHA || len(detail.Files) != 2 || !strings.Contains(detail.Patch, "+line2") || !strings.Contains(detail.Patch, "+hello") {
		t.Fatalf("unexpected stash detail: %+v", detail)
	}

	if missing := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/stashes/deadbeef", "", ""); missing.Code != 400 {
		t.Fatalf("missing stash expected 400 got %d %s", missing.Code, missing.Body.String())
	}
	if denied := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/stashes/"+stashes[0].SHA, "", "other"); denied.Code != 403 && denied.Code != 404 {
		t.Fatalf("non-owner=%d %s", denied.Code, denied.Body.String())
	}
}

func TestBranchesDeleteBulkProtectedNeedsForceAndRemoteNormalRoute(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)

	bare := filepath.Join(t.TempDir(), "origin.git")
	if err := os.MkdirAll(bare, 0700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, bare, "init", "--bare", "-b", "main")
	if err := os.WriteFile(filepath.Join(f.root, "base.txt"), []byte("base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "base.txt")
	fixtureGit(t, f.root, "commit", "-m", "base")
	fixtureGit(t, f.root, "remote", "add", "origin", bare)
	fixtureGit(t, f.root, "push", "-u", "origin", "main")

	// Merged branch + pushed to origin.
	fixtureGit(t, f.root, "branch", "merged-br")
	fixtureGit(t, f.root, "push", "origin", "merged-br")

	// Unmerged branch with its own commit.
	fixtureGit(t, f.root, "checkout", "-b", "unmerged-br")
	if err := os.WriteFile(filepath.Join(f.root, "extra.txt"), []byte("extra\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "extra.txt")
	fixtureGit(t, f.root, "commit", "-m", "unmerged")
	fixtureGit(t, f.root, "checkout", "main")

	body := `{"items":[` +
		`{"name":"main"},` +
		`{"name":"refs/heads/merged-br"},` +
		`{"name":"unmerged-br"},` +
		`{"name":"merged-br","remote":"origin"}` +
		`]}`
	res := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/branches/delete", body, "")
	if res.Code != 200 {
		t.Fatalf("bulk delete=%d %s", res.Code, res.Body.String())
	}
	var got gitservice.BranchDeleteResp
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil || len(got.Results) != 4 {
		t.Fatalf("unexpected resp=%+v err=%v", got, err)
	}
	if got.Results[0].LocalDeleted || got.Results[0].Error == nil {
		t.Fatalf("main must be protected: %+v", got.Results[0])
	}
	if got.Results[1].LocalDeleted || got.Results[1].Error == nil {
		t.Fatalf("qualified ref must be rejected: %+v", got.Results[1])
	}
	if got.Results[2].LocalDeleted || !got.Results[2].NeedsForce {
		t.Fatalf("unmerged branch must set needs_force: %+v", got.Results[2])
	}
	if !got.Results[3].LocalDeleted || !got.Results[3].RemoteDeleted || got.Results[3].Error != nil {
		t.Fatalf("merged branch should delete locally and remotely: %+v", got.Results[3])
	}

	if empty := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/branches/delete", `{"items":[]}`, ""); empty.Code != 400 {
		t.Fatalf("empty items expected 400 got %d %s", empty.Code, empty.Body.String())
	}
	if denied := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/branches/delete", `{"items":[{"name":"unmerged-br"}]}`, "other"); denied.Code != 403 && denied.Code != 404 {
		t.Fatalf("non-owner=%d %s", denied.Code, denied.Body.String())
	}
}
