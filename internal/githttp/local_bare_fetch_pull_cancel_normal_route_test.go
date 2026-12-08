package githttp

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalBareRemoteFetchPullRejectionAndCancelPreservesRepoState(t *testing.T) {
	f := fixtureHTTP(t)
	bare := t.TempDir()
	fixtureGit(t, bare, "init", "--bare", "-b", "main")

	if err := os.WriteFile(filepath.Join(f.root, "a.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "a.txt")
	fixtureGit(t, f.root, "commit", "-m", "Base")
	fixtureGit(t, f.root, "remote", "add", "origin", bare)
	fixtureGit(t, f.root, "push", "-u", "origin", "main")

	// Diverge remote via a sibling clone
	peer := t.TempDir()
	fixtureGit(t, peer, "clone", bare, ".")
	fixtureGit(t, peer, "config", "user.name", "Peer")
	fixtureGit(t, peer, "config", "user.email", "peer@example.invalid")
	if err := os.WriteFile(filepath.Join(peer, "remote.txt"), []byte("r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, peer, "add", "remote.txt")
	fixtureGit(t, peer, "commit", "-m", "Remote diverge")
	fixtureGit(t, peer, "push", "origin", "main")

	// Diverge local commit
	if err := os.WriteFile(filepath.Join(f.root, "local.txt"), []byte("l\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "local.txt")
	fixtureGit(t, f.root, "commit", "-m", "Local diverge")
	headBefore := group1GitOut(t, f.root, "rev-parse", "HEAD")
	repo := register(t, f)

	// 1. Fetch from local bare remote succeeds
	if fe := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/fetch", "", ""); fe.Code != 200 {
		t.Fatalf("POST /fetch failed: %d %s", fe.Code, fe.Body.String())
	}
	// 2. Pull with ff_only rejects cleanly and preserves HEAD
	pull := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/pull", `{"mode":"ff_only"}`, "")
	if pull.Code == 200 {
		t.Fatalf("expected diverged ff_only pull to fail, got 200 %s", pull.Body.String())
	}
	if headAfter := group1GitOut(t, f.root, "rev-parse", "HEAD"); headAfter != headBefore {
		t.Fatalf("HEAD changed after rejected ff_only pull: %s -> %s", headBefore, headAfter)
	}
	// 3. Canceled fetch leaves repo state clean and unchanged
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("POST", "/api/v1/repos/"+repo.ID+"/fetch", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if headCancel := group1GitOut(t, f.root, "rev-parse", "HEAD"); headCancel != headBefore {
		t.Fatalf("HEAD changed after canceled fetch: %s -> %s", headBefore, headCancel)
	}
}
