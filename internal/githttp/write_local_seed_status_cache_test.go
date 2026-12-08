package githttp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPostCheckoutAndStageSeedStatusCacheEliminatingDuplicateStatusWalk(t *testing.T) {
	f := fixtureHTTP(t)
	if err := os.WriteFile(filepath.Join(f.root, "seed.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "seed.txt")
	fixtureGit(t, f.root, "commit", "-m", "Initial commit")
	repo := register(t, f)

	// Checkout a new branch (writeLocal invalidates + computes fresh status via statusBody)
	co := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/checkout", `{"branch":"feat/fast-status","create":true}`, "")
	if co.Code != 200 {
		t.Fatalf("POST /checkout failed: %d %s", co.Code, co.Body.String())
	}

	// Immediate follow-up GET /status must hit the seeded status cache (zero duplicate git status spawn)
	st := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status", "", "")
	if st.Code != 200 || st.Header().Get("x-otto-status-cache") != "hit" {
		t.Fatalf("expected immediate post-checkout GET /status cache hit, got code=%d header=%q body=%s", st.Code, st.Header().Get("x-otto-status-cache"), st.Body.String())
	}

	// Explicit ?fresh=true must still bypass cache
	fresh := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status?fresh=true", "", "")
	if fresh.Code != 200 || fresh.Header().Get("x-otto-status-cache") != "miss" {
		t.Fatalf("expected ?fresh=true to bypass cache, got code=%d header=%q", fresh.Code, fresh.Header().Get("x-otto-status-cache"))
	}
}
