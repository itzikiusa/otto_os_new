package issues

import (
	"os"
	"testing"
)

func TestSourceJiraMergeDevDetail(t *testing.T) {
	raw, e := os.ReadFile("testdata/source-jira-dev-detail.json")
	if e != nil {
		t.Fatal(e)
	}
	body, e := issueJSON(raw)
	if e != nil {
		t.Fatal(e)
	}
	var out DevStatus
	mergeDevDetail(&out, body)
	if len(out.Commits) != 1 {
		t.Fatal(out)
	}
	c := out.Commits[0]
	if c.ID != "abc1234def5678" || c.Message != "Fix login crash" || c.Author != "Alice Smith" || c.Timestamp != "2024-01-15T10:00:00.000Z" || c.Repo != "acme/web" {
		t.Fatal(c)
	}
	if len(out.Branches) != 1 {
		t.Fatal(out)
	}
	b := out.Branches[0]
	if b.Name != "feature/PROJ-123-fix" || b.Repo != "acme/web" || b.LastCommit == nil || *b.LastCommit != "abc1234" {
		t.Fatal(b)
	}
	if len(out.PullRequests) != 1 {
		t.Fatal(out)
	}
	p := out.PullRequests[0]
	if p.ID != "42" || p.Status != "OPEN" || p.URL != "https://github.com/acme/web/pull/42" || p.Repo != "acme/web" {
		t.Fatal(p)
	}
	mergeDevDetail(&out, body)
	if len(out.Commits) != 2 || len(out.PullRequests) != 2 {
		t.Fatal(out)
	}
	dedupeDevStatus(&out)
	if len(out.Commits) != 1 || len(out.Branches) != 1 || len(out.PullRequests) != 1 {
		t.Fatal(out)
	}
	out = DevStatus{}
	mergeDevDetail(&out, map[string]any{})
	if len(out.Commits) != 0 || len(out.Branches) != 0 || len(out.PullRequests) != 0 {
		t.Fatal(out)
	}
}
