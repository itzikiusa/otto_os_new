package findingsrepo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/issues"
	"otto/internal/secrets"
	"sync/atomic"
	"testing"
)

func TestSourceFindingJiraRealClientMockServiceAndIdempotency(t *testing.T) {
	s, r, ev, _ := findingWorkflowFixture(t)
	ctx := context.Background()
	u, e := identity.New(r.store).Create(ctx, "jira-create-owner", "unused", "Jira Owner", true)
	if e != nil {
		t.Fatal(e)
	}
	var count atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		count.Add(1)
		if req.Method != "POST" || req.URL.Path != "/rest/api/3/issue" {
			t.Error(req.Method, req.URL.Path)
		}
		email, token, ok := req.BasicAuth()
		if !ok || email != "private@example.invalid" || token != "private-token" {
			t.Error("missing expected private credential")
		}
		var body struct {
			Fields struct {
				Project struct {
					Key string `json:"key"`
				} `json:"project"`
				IssueType struct {
					Name string `json:"name"`
				} `json:"issuetype"`
				Summary string `json:"summary"`
			} `json:"fields"`
		}
		if e := json.NewDecoder(req.Body).Decode(&body); e != nil || body.Fields.Project.Key != "PROJ" || body.Fields.IssueType.Name != "Bug" || body.Fields.Summary != "SQL injection" {
			t.Error(body, e)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"key":"PROJ-42"}`))
	}))
	defer upstream.Close()
	repo := issues.NewRepository(r.store)
	_, e = repo.CreateAccount(ctx, issues.NewIssueAccount{UserID: u.ID, Provider: issues.Jira, Label: "mock", Email: "private@example.invalid", TokenRef: "mock-token", BaseURL: upstream.URL})
	if e != nil {
		t.Fatal(e)
	}
	sec := secrets.NewFileStore(t.TempDir())
	if e = sec.Put("mock-token", "private-token"); e != nil {
		t.Fatal(e)
	}
	clients := issues.NewClientPool()
	defer clients.CloseIdleConnections()
	j, e := NewJiraWorkflow(JiraWorkflowOptions{Store: r.store, Workflow: s, Issues: repo, Clients: clients, Secrets: sec})
	if e != nil {
		t.Fatal(e)
	}
	f, _, e := r.Upsert(ctx, sample("jira-create"))
	if e != nil {
		t.Fatal(e)
	}
	sub := s.Bus.Subscribe()
	defer sub.Close()
	for range 2 {
		got, e := j.Convert(ctx, u, f.ID, JiraRequest{ProjectKey: "PROJ"})
		if e != nil || got.JiraKey == nil || *got.JiraKey != "PROJ-42" || got.JiraURL == nil || *got.JiraURL != upstream.URL+"/browse/PROJ-42" {
			t.Fatal(got, e)
		}
	}
	if count.Load() != 1 {
		t.Fatal(count.Load())
	}
	history, e := ev.ListForFinding(ctx, f.ID)
	if e != nil || len(history) != 1 || history[0].Kind != "jira_created" {
		t.Fatal(history, e)
	}
	event, e := sub.TryRecv()
	if _, ok := event.(events.FindingUpdated); e != nil || !ok {
		t.Fatal(event, e)
	}
}
