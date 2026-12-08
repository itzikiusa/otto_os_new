package workflows

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/issues"
	"otto/internal/secrets"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPrepareSourceKeyPrecedenceAndBoundaries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ p, input, want string }{
		{`{"key":" trusted/verbatim "}`, `{"jira_ticket":"AB-1"}`, "trusted/verbatim"},
		{`{}`, `{"jira_ticket":"https://site/browse/ab-1","prompt":"CD-2"}`, "AB-1"},
		{`{}`, `{"jira_ticket":"N/A","prompt":"please AB-1 now","msg":"CD-2"}`, "AB-1"},
		{`{}`, `{"prompt":"ab-1 A-2 ABCDEFGHIJK-1 AB-12345678 xAB-1 AB-1x","msg":"K2X-77."}`, "K2X-77"},
		{`{}`, `{"prompt":"éAB-1234567é"}`, "AB-1234567"},
		{`{}`, `{"prompt":"ab-1","msg":"none"}`, ""},
	} {
		got := ExtractJiraKey(json.RawMessage(tc.p), json.RawMessage(tc.input))
		if got != tc.want {
			t.Fatal(tc, got)
		}
	}
}

func TestPrepareIssueMarkdownIncludesFullSourceSections(t *testing.T) {
	t.Parallel()
	priority, estimate := "High", "3"
	i := issues.IssueFull{Key: "AB-1", Summary: "Private", URL: "https://example.invalid/AB-1", Status: "Open", IssueType: "Task", Assignee: &issues.JiraUser{DisplayName: "A"}, Reporter: &issues.JiraUser{DisplayName: "R"}, Priority: &priority, Labels: []string{"one", "two"}, Estimate: &estimate, DescriptionMD: "body", Fields: []issues.JiraField{{Name: "Skip", Value: "  "}, {Name: "Custom", Value: "value"}}, Comments: []issues.IssueComment{{Author: "C", Created: "date", BodyMD: "comment"}}, Links: []issues.JiraLink{{Rel: "blocks", Key: "CD-2", Summary: "Other", IssueType: "Bug", Status: "Done"}}, Attachments: []issues.JiraAttachment{{Filename: "a.txt", MIME: "text/plain", Size: 4, Author: "A"}}}
	want := "# AB-1: Private\n\n- URL: https://example.invalid/AB-1\n- Status: Open\n- Type: Task\n- Assignee: A\n- Reporter: R\n- Priority: High\n- Labels: one, two\n- Estimate: 3\n\n## Description\n\nbody\n\n## Fields\n\n- **Custom**: value\n\n## Comments\n\n**C** (date):\ncomment\n\n## Links\n\n- blocks CD-2 — Other (Bug, Done)\n\n## Attachments\n\n- a.txt (text/plain, 4 bytes) — A\n\n"
	if got := RenderIssueMarkdown(i); got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func prepareService(t *testing.T) (*Service, *Store, *WorkflowContextHost) {
	t.Helper()
	s, store, _, _ := workflowService(t)
	s.Close()
	h := &WorkflowContextHost{Issues: issues.NewRepository(store.db), Clients: issues.NewClientPool(), Secrets: secrets.NewFileStore(t.TempDir())}
	t.Cleanup(h.Clients.CloseIdleConnections)
	o := s.o
	o.Context = h
	owned, e := NewService(o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(owned.Close)
	return owned, store, h
}

func TestPrepareActualJiraFetchPersistsPrivateContext(t *testing.T) {
	t.Parallel()
	s, store, h := prepareService(t)
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/rest/api/3/issue/AB-1" || r.URL.Query().Get("expand") != "changelog,names,renderedFields" {
			t.Error(r.URL)
		}
		if user, pass, ok := r.BasicAuth(); !ok || user != "fixture@example.invalid" || pass != "private-token" {
			t.Error("real credential not attached")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","key":"AB-1","fields":{"summary":"Private issue","status":{"name":"Open"},"issuetype":{"name":"Task"},"description":"fixture body","labels":[],"comment":{"comments":[]}},"names":{}}`))
	}))
	defer peer.Close()
	if e := h.Secrets.Put("private-token-ref", "private-token"); e != nil {
		t.Fatal(e)
	}
	if _, e := h.Issues.CreateAccount(context.Background(), issues.NewIssueAccount{UserID: "u", Provider: issues.Jira, Label: "private", Email: "fixture@example.invalid", TokenRef: "private-token-ref", BaseURL: peer.URL}); e != nil {
		t.Fatal(e)
	}
	wf, e := store.Create(context.Background(), "w", "Prepare", "", "", Graph{Nodes: []Node{{ID: "context", Kind: "prepare_context", Params: json.RawMessage(`{}`)}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{"jira_ticket":"ab-1"}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, r.ID)
	awaitOwnedExit(t, s, r.ID)
	if got.Status != RunSuccess || calls.Load() != 1 || !strings.Contains(string(got.Nodes[0].Output), `"fetched":true`) || !strings.Contains(string(got.Nodes[0].Output), "Private issue") {
		t.Fatal(got, calls.Load())
	}
	file, e := os.ReadFile(filepath.Join(s.o.DataDir, "workflow-context", r.ID, "jira-AB-1.md"))
	if e != nil || !strings.Contains(string(file), "# AB-1: Private issue") {
		t.Fatal(string(file), e)
	}
	if len(got.Nodes[0].Sessions) != 0 || strings.Contains(strings.Join(got.Nodes[0].Logs, "\n"), "private-token") {
		t.Fatal(got.Nodes[0])
	}
}
