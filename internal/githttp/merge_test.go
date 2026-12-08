package githttp

import (
	"context"
	"net/http"
	"os"
	"otto/internal/gitcmd"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
)

func fixtureGit(t *testing.T, root string, args ...string) {
	t.Helper()
	cmd := gitcmd.HardenedStdCommand(args...)
	gitcmd.TestHermetic(cmd)
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git%v=%v %s", args, err, out)
	}
}
func TestMergeHTTPPreviewIsViewerAndResolveIsEditorWithNormalConflictResult(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	path := filepath.Join(f.root, "file")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func() {
		t.Helper()
		fixtureGit(t, f.root, "add", "file")
		fixtureGit(t, f.root, "commit", "-m", "fixture")
	}
	write("base\n")
	commit()
	fixtureGit(t, f.root, "checkout", "-b", "feature")
	write("theirs\n")
	commit()
	fixtureGit(t, f.root, "checkout", "main")
	write("ours\n")
	commit()
	if err := f.handler.o.Workspaces.SetMember(context.Background(), f.workspace, f.other.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	preview := request(t, f, http.MethodPost, "/api/v1/repos/"+repo.ID+"/merge/preview", `{"source":"feature","target":"main"}`, "other")
	if preview.Code != 200 {
		t.Fatalf("preview=%d %s", preview.Code, preview.Body.String())
	}
	merge := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/merge", `{"source":"feature","target":"main"}`, "")
	if merge.Code != 200 {
		t.Fatalf("merge=%d %s", merge.Code, merge.Body.String())
	}
	read := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/conflict?path=file", "", "other")
	if read.Code != 200 {
		t.Fatalf("conflict=%d %s", read.Code, read.Body.String())
	}
	forbidden := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/conflict/resolve", `{"path":"file","content":"planted\n"}`, "other")
	if forbidden.Code != 403 {
		t.Fatalf("viewer resolve=%d", forbidden.Code)
	}
	resolve := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/conflict/resolve", `{"path":"file","content":"resolved\n"}`, "")
	if resolve.Code != 200 {
		t.Fatalf("resolve=%d %s", resolve.Code, resolve.Body.String())
	}
	complete := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/merge/commit", `{}`, "")
	if complete.Code != 200 {
		t.Fatalf("complete=%d %s", complete.Code, complete.Body.String())
	}
}
