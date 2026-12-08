package githttp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBlameHTTPRequiresPathAndDefaultsEmptyRevision(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	path := "/api/v1/repos/" + repo.ID + "/blame"
	if err := os.WriteFile(filepath.Join(f.root, "-file"), []byte("one\ntwo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "--", "-file")
	fixtureGit(t, f.root, "commit", "-m", "blamefixture")
	if got := request(t, f, "GET", path, "", ""); got.Code != 400 {
		t.Fatalf("missingpath=%d %s", got.Code, got.Body.String())
	}
	if got := request(t, f, "GET", path+"?path=-file&rev=%20", "", ""); got.Code != 200 || !strings.Contains(got.Body.String(), "blamefixture") {
		t.Fatalf("blame=%d %s", got.Code, got.Body.String())
	}
}
