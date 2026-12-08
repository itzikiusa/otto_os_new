package product

import (
	"context"
	"errors"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestSourceAuthorizeAccountIDOwnerRootOKStrangerForbidden(t *testing.T) {
	_, svc := serviceFixture(t)
	ctx := context.Background()
	a, e := svc.issues.CreateAccount(ctx, issues.NewIssueAccount{UserID: "owner", Provider: issues.Jira, Label: "Jira", BaseURL: "https://example.atlassian.net"})
	if e != nil {
		t.Fatal(e)
	}
	if e = svc.AuthorizeAccountID(ctx, a.ID, identity.User{ID: "owner"}); e != nil {
		t.Fatal(e)
	}
	if e = svc.AuthorizeAccountID(ctx, a.ID, identity.User{ID: "root", IsRoot: true}); e != nil {
		t.Fatal(e)
	}
	e = svc.AuthorizeAccountID(ctx, a.ID, identity.User{ID: "stranger"})
	var c core.Error
	if !errors.As(e, &c) || c.Kind != core.Forbidden {
		t.Fatal(e)
	}
}
func TestSourceAuthorizeStoryAccountGuardsBoundCredential(t *testing.T) {
	repo, svc := serviceFixture(t)
	ctx := context.Background()
	a, e := svc.issues.CreateAccount(ctx, issues.NewIssueAccount{UserID: "owner", Provider: issues.Jira, Label: "Jira", BaseURL: "https://example.atlassian.net"})
	if e != nil {
		t.Fatal(e)
	}
	s, e := repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "jira", AccountID: a.ID, SourceKey: "PROJ-1", Title: "Bound", URL: "https://jira/PROJ-1", Stage: "imported", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	if e = svc.AuthorizeStoryAccount(ctx, s.ID, identity.User{ID: "owner"}); e != nil {
		t.Fatal(e)
	}
	e = svc.AuthorizeStoryAccount(ctx, s.ID, identity.User{ID: "stranger"})
	var c core.Error
	if !errors.As(e, &c) || c.Kind != core.Forbidden {
		t.Fatal(e)
	}
	draft, e := svc.CreateDraft(ctx, "ws", "stranger", ptr("D"))
	if e != nil {
		t.Fatal(e)
	}
	if e = svc.AuthorizeStoryAccount(ctx, draft.Story.ID, identity.User{ID: "stranger"}); e != nil {
		t.Fatal(e)
	}
}
func TestSourceRecordImportStoresStoryVersionEventWithoutNetwork(t *testing.T) {
	repo, svc := serviceFixture(t)
	ctx := context.Background()
	req := ImportStoryReq{SourceKind: "jira", AccountID: "arbitrary", SourceKey: "TEST-42"}
	src := FetchedSource{Title: "My Test Story", URL: "https://jira.example.com/TEST-42", BodyMD: "## Summary\n\nThis is the story body.", RawJSON: ptr(`{"key":"TEST-42"}`), IssueType: ptr("Epic")}
	d, e := svc.recordImport(ctx, "ws", req, "user", src)
	if e != nil {
		t.Fatal(e)
	}
	if d.Story.Stage != "imported" {
		t.Fatal(d)
	}
	if d.Story.SourceKey != "TEST-42" {
		t.Fatal(d)
	}
	if d.Story.IssueType == nil || *d.Story.IssueType != "Epic" {
		t.Fatal(d)
	}
	if d.Source == nil {
		t.Fatal("source version missing")
	}
	if d.Source.Kind != "source" {
		t.Fatal(d)
	}
	if !strings.Contains(d.Source.BodyMD, "This is the story body.") {
		t.Fatal(d)
	}
	ev, e := repo.ListEvents(ctx, d.Story.ID, ptr("source"))
	if e != nil {
		t.Fatal(e)
	}
	if len(ev) != 1 {
		t.Fatal(ev)
	}
	if ev[0].Kind != "imported" {
		t.Fatal(ev)
	}
}
