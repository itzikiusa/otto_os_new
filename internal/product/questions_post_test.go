package product

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSourcePostQuestionsCombinedCommentAndStatusOriginal(t *testing.T) {
	var posts atomic.Int32
	var mu sync.Mutex
	bodyText := ""
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" && r.URL.Path == "/rest/api/3/issue/PROJ-10" {
			_, _ = w.Write([]byte(strings.ReplaceAll(issueJSON("Original story"), "PROJ-5", "PROJ-10")))
			return
		}
		if r.Method != "POST" || r.URL.Path != "/rest/api/3/issue/PROJ-10/comment" {
			t.Error(r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		b, e := io.ReadAll(r.Body)
		if e != nil {
			t.Error(e)
		}
		mu.Lock()
		bodyText = string(b)
		mu.Unlock()
		posts.Add(1)
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"id":"42","self":"https://jira.example.invalid/comments/42"}`))
	}))
	defer peer.Close()
	repo, svc := serviceFixture(t)
	ctx := context.Background()
	account, e := svc.issues.CreateAccount(ctx, issues.NewIssueAccount{UserID: "owner", Provider: issues.Jira, Label: "Private comment", BaseURL: peer.URL, TokenRef: "private-comment-token"})
	if e != nil {
		t.Fatal(e)
	}
	if e = svc.secrets.Put("private-comment-token", "synthetic-test-token"); e != nil {
		t.Fatal(e)
	}
	detail, e := svc.ImportStory(ctx, "ws", ImportStoryReq{SourceKind: "jira", AccountID: account.ID, SourceKey: "PROJ-10"}, "owner")
	if e != nil {
		t.Fatal(e)
	}
	add := func(text, category string) productrepo.ProductQuestion {
		q, e := repo.CreateQuestion(ctx, productrepo.NewQuestion{StoryID: detail.Story.ID, Text: text, Category: category, CreatedBy: "owner"})
		if e != nil {
			t.Fatal(e)
		}
		return q
	}
	q1, q2, q3 := add("What is the rollback plan?", "risk"), add("How will success be measured?", "scope"), add("Already settled?", "scope")
	if _, e = repo.UpdateQuestion(ctx, q3.ID, productrepo.QuestionPatch{Status: ptr("answered"), Answer: ptr(ptr("yes"))}); e != nil {
		t.Fatal(e)
	}
	result, e := svc.PostQuestions(ctx, detail.Story.ID, []string{q1.ID, q2.ID, q3.ID}, nil, "owner")
	if e != nil {
		t.Fatal(e)
	}
	settled, e := repo.GetQuestion(ctx, q3.ID)
	if e != nil {
		t.Fatal(e)
	}
	if settled.Status != "answered" {
		t.Fatal(settled)
	}
	if settled.PostedRef != nil {
		t.Fatal(settled)
	}
	if len(result) != 2 {
		t.Fatal(result)
	}
	for _, item := range result {
		if item.Reference.ID != "42" {
			t.Fatal(item)
		}
		if item.Reference.URL == nil || !strings.Contains(*item.Reference.URL, "42") {
			t.Fatal(item)
		}
	}
	updated1, e := repo.GetQuestion(ctx, q1.ID)
	if e != nil {
		t.Fatal(e)
	}
	if updated1.Status != "posted" {
		t.Fatal(updated1)
	}
	if updated1.PostedRef == nil {
		t.Fatal(updated1)
	}
	updated2, e := repo.GetQuestion(ctx, q2.ID)
	if e != nil {
		t.Fatal(e)
	}
	if updated2.Status != "posted" {
		t.Fatal(updated2)
	}
	if updated2.PostedRef == nil {
		t.Fatal(updated2)
	}
	events, e := repo.ListEvents(ctx, detail.Story.ID, ptr("questions"))
	if e != nil {
		t.Fatal(e)
	}
	if len(events) != 1 {
		t.Fatal(events)
	}
	if events[0].Kind != "question_posted" {
		t.Fatal(events)
	}
	if !strings.Contains(events[0].Summary, "PROJ-10") {
		t.Fatal(events)
	}
	if !strings.Contains(events[0].Summary, "2") {
		t.Fatal(events)
	}
	if posts.Load() != 1 {
		t.Fatal(posts.Load())
	}
	mu.Lock()
	body := bodyText
	mu.Unlock()
	if !strings.Contains(body, "rollback plan") && !strings.Contains(body, "What is the rollback plan") {
		t.Fatal(body)
	}
	if !strings.Contains(body, "success") && !strings.Contains(body, "How will success") {
		t.Fatal(body)
	}
}

func TestPostQuestionsEmptySelectionDoesNotRequireStoryOrCredential(t *testing.T) {
	_, svc := serviceFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	results, e := svc.PostQuestions(ctx, "nonexistent-story", []string{}, nil, "owner")
	if e != nil || results == nil || len(results) != 0 {
		t.Fatal(results, e)
	}
}
