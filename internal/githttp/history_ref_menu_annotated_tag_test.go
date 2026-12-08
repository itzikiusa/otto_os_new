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

func tagMenuGitOut(t *testing.T, root string, args ...string) string {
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

func TestHistoryRefMenuCreateAndDeleteAnnotatedTagNormalRoute(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	if err := os.WriteFile(filepath.Join(f.root, "history.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "history.txt")
	fixtureGit(t, f.root, "commit", "-m", "History base")
	headSHA := tagMenuGitOut(t, f.root, "rev-parse", "HEAD")
	repo := register(t, f)

	// Non-owner cannot create or delete annotated tags via ref-menu routes.
	if denied := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/tag", `{"name":"v9.9.9","sha":"`+headSHA+`","message":"hijack"}`, "other"); denied.Code != 403 && denied.Code != 404 {
		t.Fatalf("non-owner tag create expected 403/404 got %d %s", denied.Code, denied.Body.String())
	}

	// Owner creates annotated tag from History ref-menu action.
	createRes := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/tag", `{"name":"v3.1.0","sha":"`+headSHA+`","message":"Release v3.1.0"}`, "")
	if createRes.Code != 200 {
		t.Fatalf("POST /tag=%d %s", createRes.Code, createRes.Body.String())
	}

	// GET /refs surfaces the new annotated tag peeled to headSHA.
	refs1 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/refs", "", "")
	if refs1.Code != 200 {
		t.Fatalf("GET /refs=%d %s", refs1.Code, refs1.Body.String())
	}
	var r1 gitservice.RefsResponse
	if err := json.Unmarshal(refs1.Body.Bytes(), &r1); err != nil {
		t.Fatal(err)
	}
	if len(r1.Tags) != 1 || r1.Tags[0].Name != "v3.1.0" || r1.Tags[0].SHA != headSHA {
		t.Fatalf("expected annotated tag v3.1.0 at %s, got %+v", headSHA, r1.Tags)
	}

	// Owner deletes tag from History ref-menu action -> GET /refs removes it cleanly.
	delRes := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/tag/delete", `{"name":"v3.1.0"}`, "")
	if delRes.Code != 200 {
		t.Fatalf("POST /tag/delete=%d %s", delRes.Code, delRes.Body.String())
	}
	refs2 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/refs", "", "")
	var r2 gitservice.RefsResponse
	if err := json.Unmarshal(refs2.Body.Bytes(), &r2); err != nil {
		t.Fatal(err)
	}
	if len(r2.Tags) != 0 {
		t.Fatalf("expected 0 tags after ref-menu delete, got %+v", r2.Tags)
	}
}
