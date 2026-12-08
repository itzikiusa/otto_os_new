package githttp

import (
	"encoding/json"
	"os"
	"otto/internal/gitcmd"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"testing"
)

func group1GitOut(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := gitcmd.HardenedStdCommand(args...)
	gitcmd.TestHermetic(cmd)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git%v=%v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestAnnotatedTagSortPeelAndTimezoneFixtureNormalRoute verifies annotated tags
// peel to the target commit SHA (%(*objectname)), sort newest creatordate first
// across distinct timezone offsets, and tie-break equal instants by refname asc.
func TestAnnotatedTagSortPeelAndTimezoneFixtureNormalRoute(t *testing.T) {
	f := fixtureHTTP(t)
	t.Setenv("GIT_AUTHOR_DATE", "2025-06-01T10:00:00+00:00")
	t.Setenv("GIT_COMMITTER_DATE", "2025-06-01T10:00:00+00:00")
	fixtureGit(t, f.root, "commit", "--allow-empty", "-m", "Base commit")
	baseSHA := group1GitOut(t, f.root, "rev-parse", "HEAD")

	// Two annotated tags at the EXACT same UTC instant expressed in different timezones (+02:00 vs -05:00):
	// 2026-03-15T14:00:00+02:00 == 2026-03-15T07:00:00-05:00 == 2026-03-15T12:00:00Z
	// Tie-break must be refname ascending: v1.0.0-alpha before v1.0.0-zeta.
	t.Setenv("GIT_COMMITTER_DATE", "2026-03-15T14:00:00+02:00")
	fixtureGit(t, f.root, "tag", "-a", "v1.0.0-zeta", "-m", "Annotated zeta +0200")
	t.Setenv("GIT_COMMITTER_DATE", "2026-03-15T07:00:00-05:00")
	fixtureGit(t, f.root, "tag", "-a", "v1.0.0-alpha", "-m", "Annotated alpha -0500")

	if err := os.WriteFile(filepath.Join(f.root, "tz.txt"), []byte("tz\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "tz.txt")
	t.Setenv("GIT_AUTHOR_DATE", "2026-03-15T12:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2026-03-15T12:00:00Z")
	fixtureGit(t, f.root, "commit", "-m", "Second commit")
	secondSHA := group1GitOut(t, f.root, "rev-parse", "HEAD")

	t.Setenv("GIT_COMMITTER_DATE", "2026-03-15T15:30:00+03:00")
	fixtureGit(t, f.root, "tag", "-a", "v2.0.0-rc1", "-m", "Newest annotated +0300", secondSHA)

	repo := register(t, f)
	resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/refs", "", "")
	if resp.Code != 200 {
		t.Fatalf("GET /refs failed: %d %s", resp.Code, resp.Body.String())
	}
	var refs gitservice.RefsResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &refs); err != nil {
		t.Fatal(err)
	}
	if len(refs.Tags) != 3 {
		t.Fatalf("expected 3 annotated tags, got %+v", refs.Tags)
	}
	wantNames := []string{"v2.0.0-rc1", "v1.0.0-alpha", "v1.0.0-zeta"}
	wantSHAs := []string{secondSHA, baseSHA, baseSHA}
	for i := range wantNames {
		if refs.Tags[i].Name != wantNames[i] {
			t.Fatalf("tag[%d] name=%q want %q (all=%+v)", i, refs.Tags[i].Name, wantNames[i], refs.Tags)
		}
		if refs.Tags[i].SHA != wantSHAs[i] {
			t.Fatalf("tag[%d] (%s) peeled SHA=%q want commit SHA %q", i, refs.Tags[i].Name, refs.Tags[i].SHA, wantSHAs[i])
		}
	}
}
