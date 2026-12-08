package githttp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRepoOpsHTTPUseExactRoutesAndRefreshOriginBinding(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	base := "/api/v1/repos/" + repo.ID
	for _, action := range []string{"pull-mode", "commit-config", "remotes"} {
		got := request(t, f, "GET", base+"/"+action, "", "")
		if got.Code != 200 {
			t.Fatalf("%s=%d %s", action, got.Code, got.Body.String())
		}
	}
	for _, body := range []string{`{"op":"add","name":"origin","url":"https://example.invalid/team/repo.git"}`, `{"op":"set_url","name":"origin","url":"https://github.com/fixture/repo.git"}`, `{"op":"remove","name":"origin"}`} {
		got := request(t, f, "POST", base+"/remotes", body, "")
		if got.Code != 200 {
			t.Fatalf("remotes=%d %s", got.Code, got.Body.String())
		}
	}
	if err := os.WriteFile(filepath.Join(f.root, "file"), []byte("base"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", ".")
	fixtureGit(t, f.root, "commit", "-m", "base")
	fixtureGit(t, f.root, "branch", "onto")
	if got := request(t, f, "GET", base+"/rebase-preview?onto=onto", "", ""); got.Code != 200 {
		t.Fatalf("preview=%d %s", got.Code, got.Body.String())
	}
	if got := request(t, f, "POST", base+"/rebase", `{"onto":"onto"}`, ""); got.Code != 200 {
		t.Fatalf("rebase=%d %s", got.Code, got.Body.String())
	}
}
