package findingsrepo

import (
	"context"
	"otto/internal/identity"
	"otto/internal/issues"
	"otto/internal/secrets"
	"strings"
	"testing"
)

func TestSourceFindingJiraSelectionMissingSecretAndClaims(t *testing.T) {
	s, r, _, _ := findingWorkflowFixture(t)
	ctx := context.Background()
	u, e := identity.New(r.store).Create(ctx, "jira-owner", "unused", "Owner", true)
	if e != nil {
		t.Fatal(e)
	}
	repo := issues.NewRepository(r.store)
	j, e := NewJiraWorkflow(JiraWorkflowOptions{Store: r.store, Workflow: s, Issues: repo, Clients: issues.NewClientPool(), Secrets: secrets.NewFileStore(t.TempDir())})
	if e != nil {
		t.Fatal(e)
	}
	f, _, e := r.Upsert(ctx, sample("selection"))
	if e != nil {
		t.Fatal(e)
	}
	if !claimFindingJira(f.ID) {
		t.Fatal("claim busy")
	}
	_, e = j.Convert(ctx, u, f.ID, JiraRequest{ProjectKey: "P"})
	releaseFindingJira(f.ID)
	if e == nil || !strings.Contains(e.Error(), "already being created") {
		t.Fatal(e)
	}
	a, e := repo.CreateAccount(ctx, issues.NewIssueAccount{UserID: u.ID, Provider: issues.Jira, Label: "one", Email: "private", TokenRef: "missing", BaseURL: "https://one.example.invalid"})
	if e != nil {
		t.Fatal(e)
	}
	_, e = j.Convert(ctx, u, f.ID, JiraRequest{ProjectKey: "P"})
	if e == nil || !strings.Contains(e.Error(), "Jira token missing") {
		t.Fatal(e)
	}
	if _, e = repo.CreateAccount(ctx, issues.NewIssueAccount{UserID: u.ID, Provider: issues.Jira, Label: "two", Email: "private", TokenRef: "missing2", BaseURL: "https://two.example.invalid"}); e != nil {
		t.Fatal(e)
	}
	_, e = j.Convert(ctx, u, f.ID, JiraRequest{ProjectKey: "P"})
	if e == nil || !strings.Contains(e.Error(), "several Jira accounts") {
		t.Fatal(e)
	}
	_, e = j.Convert(ctx, u, f.ID, JiraRequest{ProjectKey: "P", AccountID: &a.ID})
	if e == nil || !strings.Contains(e.Error(), "Jira token missing") {
		t.Fatal(e)
	}
	if !claimFindingJira(f.ID) {
		t.Fatal("error leaked claim")
	}
	releaseFindingJira(f.ID)
}
