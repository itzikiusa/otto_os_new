package githttp

import (
	"encoding/json"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"testing"
)

func TestRepoOverviewCompositeNormalRoute(t *testing.T) {
	f := fixtureHTTP(t)
	if err := os.WriteFile(filepath.Join(f.root, "init.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "init.txt")
	fixtureGit(t, f.root, "commit", "-m", "Initial overview commit")
	repo := register(t, f)

	if deny := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/overview", "", "other"); deny.Code != 403 {
		t.Fatalf("non-owner overview must 403, got %d %s", deny.Code, deny.Body.String())
	}

	resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/overview", "", "")
	if resp.Code != 200 {
		t.Fatalf("GET /overview failed: %d %s", resp.Code, resp.Body.String())
	}
	var payload struct {
		Status     gitservice.RepoStatus      `json:"status"`
		Refs       *gitservice.RefsResponse   `json:"refs"`
		Stashes    []gitservice.StashInfo     `json:"stashes"`
		Worktrees  []gitservice.WorktreeInfo  `json:"worktrees"`
		Submodules []gitservice.SubmoduleInfo `json:"submodules"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode overview: %v body=%s", err, resp.Body.String())
	}
	if payload.Status.Branch != "main" || payload.Refs == nil || len(payload.Refs.Local) == 0 || payload.Stashes == nil || payload.Submodules == nil {
		t.Fatalf("unexpected composite overview payload: %+v", payload)
	}
	// Follow-up GET /status reuses the status cache seeded by /overview
	st := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status", "", "")
	if st.Code != 200 || st.Header().Get("x-otto-status-cache") != "hit" {
		t.Fatalf("expected follow-up GET /status cache hit after /overview, got code=%d cache=%q", st.Code, st.Header().Get("x-otto-status-cache"))
	}
}
