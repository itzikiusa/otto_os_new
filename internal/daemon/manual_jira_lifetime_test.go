package daemon

import (
	"context"
	"net/http/httptest"
	"otto/internal/findingsrepo"
	"strings"
	"testing"
	"time"
)

func TestIntegratedManualJiraCloseFencesAlreadyLinkedResponse(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	ctx := context.Background()
	for _, q := range []string{`INSERT INTO repos(id,workspace_id,name,path,created_at)VALUES('shutdown-jira-repo','` + ws + `','private','/private','now')`, `INSERT INTO pr_reviews(id,repo_id,pr_number,created_at)VALUES('shutdown-jira-review','shutdown-jira-repo',0,'now')`} {
		if _, e := f.store.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	repo := findingsrepo.New(f.store)
	finding, _, e := repo.Upsert(ctx, findingsrepo.NewFinding{WorkspaceID: ws, RepoID: "shutdown-jira-repo", ReviewID: "shutdown-jira-review", Title: "private", Severity: "high", Fingerprint: "shutdown-jira", RunID: "private", Reviewer: "private"})
	if e != nil {
		t.Fatal(e)
	}
	key := "PRIVATE-1"
	if _, e = repo.SetFields(ctx, finding.ID, findingsrepo.FindingPatch{JiraKey: &key}); e != nil {
		t.Fatal(e)
	}
	body := &independentHeldBody{started: make(chan struct{}), release: make(chan struct{}), data: strings.NewReader(`{"project_key":"PRIVATE"}`)}
	defer body.Close()
	req := httptest.NewRequest("POST", "/api/v1/findings/"+finding.ID+"/jira", nil)
	req.Body = body
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	out := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(out, req) }()
	select {
	case <-body.started:
	case <-time.After(time.Second):
		t.Fatal("no accepted Jira body")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		body.Close()
		<-closed
		t.Fatal("Jira extraction was not interrupted/joined")
	}
	if !body.closed.Load() {
		t.Fatal("Jira body was not closed")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close returned before Jira response")
	}
	if out.Code == 200 {
		t.Fatal("Jira returned success after owner close")
	}
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed store closed", e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/findings/"+finding.ID, "", token, nil), 503)
}
