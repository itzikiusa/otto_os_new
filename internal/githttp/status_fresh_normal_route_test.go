package githttp

import (
	"encoding/json"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"testing"
)

func TestRepoStatusFreshQueryBypassesCacheNormalRoute(t *testing.T) {
	f := fixtureHTTP(t)
	if err := os.WriteFile(filepath.Join(f.root, "tracked.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "tracked.txt")
	fixtureGit(t, f.root, "commit", "-m", "init tracked")
	repo := register(t, f)

	// Warm 1s status cache
	r1 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status", "", "")
	var s1 gitservice.RepoStatus
	if r1.Code != 200 || json.Unmarshal(r1.Body.Bytes(), &s1) != nil || len(s1.Changes) != 0 {
		t.Fatalf("warm status failed: code=%d st=%+v", r1.Code, s1)
	}

	// Mutate working tree immediately inside 1s cache TTL
	if err := os.WriteFile(filepath.Join(f.root, "tracked.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "new_untracked.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// ?fresh=1 bypasses status memo immediately
	rFresh1 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status?fresh=1", "", "")
	var sf1 gitservice.RepoStatus
	if rFresh1.Code != 200 || rFresh1.Header().Get("x-otto-status-cache") != "miss" || json.Unmarshal(rFresh1.Body.Bytes(), &sf1) != nil || len(sf1.Changes) != 2 {
		t.Fatalf("expected fresh=1 cache miss with 2 changes, got code=%d cache=%q st=%+v", rFresh1.Code, rFresh1.Header().Get("x-otto-status-cache"), sf1)
	}

	// ?fresh=true also bypasses memo immediately
	if err := os.WriteFile(filepath.Join(f.root, "another.txt"), []byte("3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rFreshTrue := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status?fresh=true", "", "")
	var sf2 gitservice.RepoStatus
	if rFreshTrue.Code != 200 || rFreshTrue.Header().Get("x-otto-status-cache") != "miss" || json.Unmarshal(rFreshTrue.Body.Bytes(), &sf2) != nil || len(sf2.Changes) != 3 {
		t.Fatalf("expected fresh=true cache miss with 3 changes, got code=%d cache=%q st=%+v", rFreshTrue.Code, rFreshTrue.Header().Get("x-otto-status-cache"), sf2)
	}

	// Invalid fresh value fails closed with 400
	if bad := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status?fresh=maybe", "", ""); bad.Code != 400 {
		t.Fatalf("expected 400 for invalid fresh param, got %d", bad.Code)
	}
}
