package githttp

import (
	"encoding/json"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"testing"
)

func TestHebrewNumericSlashBranchRefAndLogIdentityNormalRoute(t *testing.T) {
	f := fixtureHTTP(t)
	if err := os.WriteFile(filepath.Join(f.root, "bidi.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "bidi.txt")
	fixtureGit(t, f.root, "commit", "-m", "בדיקה 42: mixed RTL/LTR subject")
	branch := "feature/שלום-42/fix-7"
	fixtureGit(t, f.root, "checkout", "-b", branch)
	repo := register(t, f)

	refsResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/refs", "", "")
	var refs gitservice.RefsResponse
	if refsResp.Code != 200 || json.Unmarshal(refsResp.Body.Bytes(), &refs) != nil {
		t.Fatalf("GET /refs failed: %d %s", refsResp.Code, refsResp.Body.String())
	}
	found := false
	for _, b := range refs.Local {
		if b.Name == branch && b.IsCurrent {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected current local branch %q in refs: %+v", branch, refs.Local)
	}

	logResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/log?all=true&limit=20&skip=0", "", "")
	var commits []gitservice.CommitInfo
	if logResp.Code != 200 || json.Unmarshal(logResp.Body.Bytes(), &commits) != nil || len(commits) != 1 {
		t.Fatalf("GET /log failed: %d %s", logResp.Code, logResp.Body.String())
	}
	if commits[0].Subject != "בדיקה 42: mixed RTL/LTR subject" {
		t.Fatalf("unexpected mixed-direction commit subject: %q", commits[0].Subject)
	}
}
