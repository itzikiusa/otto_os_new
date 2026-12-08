package githttp

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/gitservice"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
)

func TestRecoveryHTTPPlanSchemaAndBisectCandidateGuards(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	base := "/api/v1/repos/" + repo.ID
	for i := 0; i < 3; i++ {
		if err := os.WriteFile(filepath.Join(f.root, "file"), []byte{byte('0' + i)}, 0600); err != nil {
			t.Fatal(err)
		}
		fixtureGit(t, f.root, "add", ".")
		fixtureGit(t, f.root, "commit", "-m", "fixture")
		if i == 0 {
			fixtureGit(t, f.root, "branch", "onto")
		}
	}
	if err := f.handler.o.Workspaces.SetMember(context.Background(), f.workspace, f.other.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	preview := request(t, f, "GET", base+"/rebase/plan?onto=onto", "", "other")
	if preview.Code != 200 {
		t.Fatalf("preview=%d %s", preview.Code, preview.Body.String())
	}
	var plan gitservice.InteractivePlan
	if err := json.Unmarshal(preview.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(plan)
	if got := request(t, f, "POST", base+"/rebase/plan", string(body), "other"); got.Code != 403 {
		t.Fatalf("viewer=%d %s", got.Code, got.Body.String())
	}
	for _, body := range []string{`{"head_sha":"x","onto_sha":"onto","base_sha":"x","commits":[{"sha":"x","subject":"x","action":"exec"}]}`, `{"op":null}`, `{"op":"run"}`} {
		path := "/rebase/plan"
		if body[2] == 'o' {
			path = "/bisect"
		}
		got := request(t, f, "POST", base+path, body, "")
		want := 422
		if body == `{"op":null}` {
			want = 400
		}
		if got.Code != want {
			t.Fatalf("schema=%d %s", got.Code, got.Body.String())
		}
	}
	if got := request(t, f, "POST", base+"/rebase/plan", string(body), ""); got.Code != 200 {
		t.Fatalf("start=%d %s", got.Code, got.Body.String())
	}
	if got := request(t, f, "GET", base+"/reflog?limit=2", "", ""); got.Code != 200 {
		t.Fatalf("reflog=%d %s", got.Code, got.Body.String())
	}
	if got := request(t, f, "POST", base+"/bisect", `{"op":"start","good":"onto","bad":"HEAD"}`, ""); got.Code != 200 {
		t.Fatalf("bisect=%d %s", got.Code, got.Body.String())
	}
	if got := request(t, f, "POST", base+"/bisect", `{"op":"good","expected_head":"stale"}`, ""); got.Code != 409 {
		t.Fatalf("stale=%d %s", got.Code, got.Body.String())
	}
	if got := request(t, f, "POST", base+"/bisect", `{"op":"reset"}`, ""); got.Code != 200 {
		t.Fatalf("reset=%d %s", got.Code, got.Body.String())
	}
}
