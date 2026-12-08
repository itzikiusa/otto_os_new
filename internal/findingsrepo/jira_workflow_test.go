package findingsrepo

import (
	"context"
	"otto/internal/issues"
	"otto/internal/secrets"
	"strings"
	"testing"
)

func TestSourceFindingJiraMissingAccountAndExistingLink(t *testing.T) {
	s, r, _, u := findingWorkflowFixture(t)
	ctx := context.Background()
	j, e := NewJiraWorkflow(JiraWorkflowOptions{Store: r.store, Workflow: s, Issues: issues.NewRepository(r.store), Clients: issues.NewClientPool(), Secrets: secrets.NewFileStore(t.TempDir())})
	if e != nil {
		t.Fatal(e)
	}
	f, _, e := r.Upsert(ctx, sample("jira"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = j.Convert(ctx, u, f.ID, JiraRequest{ProjectKey: "PROJ"}); e == nil || !strings.Contains(e.Error(), "no Jira account configured") {
		t.Fatal(e)
	}
	key := "PROJ-1"
	if _, e = r.SetFields(ctx, f.ID, FindingPatch{JiraKey: &key}); e != nil {
		t.Fatal(e)
	}
	f, e = j.Convert(ctx, u, f.ID, JiraRequest{ProjectKey: "PROJ"})
	if e != nil || f.JiraKey == nil || *f.JiraKey != key {
		t.Fatal(f, e)
	}
}
func TestSourceFindingJiraDescription(t *testing.T) {
	s, r, _, _ := findingWorkflowFixture(t)
	_ = s
	f, _, e := r.Upsert(context.Background(), sample("desc"))
	if e != nil {
		t.Fatal(e)
	}
	got := JiraDescription(f)
	want := "*Otto code-review finding* (`" + f.ID + "`)\n\n*Severity:* high\n*Location:* {{src/db.rs:42-48}}\n\n*Evidence:*\n{code}\nformat(name)\n{code}\n\n*Reasoning:* user input reaches query\n\n*Suggested fix:* parameterize"
	if got != want {
		t.Fatal(got)
	}
}
