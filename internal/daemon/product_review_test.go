package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/issues"
	"otto/internal/product"
	"otto/internal/productrepo"
	"strings"
	"sync"
	"testing"
	"time"
)

type productReviewBlockedBody struct {
	entered, closed     chan struct{}
	readOnce, closeOnce sync.Once
}

func (b *productReviewBlockedBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.entered) })
	<-b.closed
	return 0, io.ErrClosedPipe
}
func (b *productReviewBlockedBody) Close() error {
	b.closeOnce.Do(func() { close(b.closed) })
	return nil
}

func TestProductIndependentCloseCancelsAndJoinsBlockedExtraction(t *testing.T) {
	f, o := privateProductHost(t)
	owner, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close(context.Background())
	body := &productReviewBlockedBody{entered: make(chan struct{}), closed: make(chan struct{})}
	defer body.Close()
	request := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/product/drafts", nil)
	request.Body = body
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+f.token)
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { owner.ServeHTTP(response, request); close(done) }()
	select {
	case <-body.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("actual authenticated extractor did not reach request body")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if e := owner.Close(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	default:
		t.Fatal("Close returned before admitted HTTP extraction joined")
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("Close left request body blocked")
	}
	stories, e := o.Repository.ListStories(context.Background())
	if e != nil || len(stories) != 0 {
		t.Fatal("canceled incomplete body created Product state", stories, e)
	}
}

func TestProductIndependentCloseCancelsAndJoinsBlockedSQL(t *testing.T) {
	f, o := privateProductHost(t)
	owner, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close(context.Background())
	f.store.Reader.SetMaxOpenConns(1)
	conn, e := f.store.Reader.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	before := f.store.Reader.Stats().WaitCount
	done := make(chan struct{})
	go func() { usageHostRequest(owner, "GET", "/api/v1/product/stories/missing", "", f.token); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for f.store.Reader.Stats().WaitCount == before && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f.store.Reader.Stats().WaitCount == before {
		t.Fatal("fixture did not actually block Reader acquisition")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if e := owner.Close(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	default:
		t.Fatal("Close left admitted SQL request unjoined")
	}
}

func TestProductIndependentConstructorInertAndExplicitReaperSharesOwner(t *testing.T) {
	f, o := privateProductHost(t)
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: f.session.WorkspaceID, SourceKind: "draft", Title: "Private interrupted", Stage: "draft", TreeKind: "story", CreatedBy: f.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	analysis, e := o.Repository.CreateAnalysis(ctx, productrepo.NewAnalysis{StoryID: story.ID, Status: "running", CreatedBy: f.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	agent, e := o.Repository.AddAnalysisAgent(ctx, productrepo.NewAnalysisAgent{AnalysisID: analysis.ID, Name: product.SummarizerNamePrefix + "private", Status: "waiting"})
	if e != nil {
		t.Fatal(e)
	}
	before, e := f.manager.ListByWorkspace(ctx, f.session.WorkspaceID)
	if e != nil {
		t.Fatal(e)
	}
	owner, e := composeProduct(ctx, f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close(ctx)
	untouched, e := o.Repository.GetAnalysis(ctx, analysis.ID)
	if e != nil || untouched.Status != "running" || untouched.FinishedAt != nil {
		t.Fatal("constructor ran boot reaper", untouched, e)
	}
	if owner.repo != o.Repository || !owner.service.UsesRepository(o.Repository) || !owner.memory.UsesMemory(o.Memory.service) {
		t.Fatal("helper replaced selected authorities")
	}
	if e := owner.runtime.ReapOrphanedAgentsOnStartup(ctx); e != nil {
		t.Fatal(e)
	}
	reaped, e := o.Repository.GetAnalysis(ctx, analysis.ID)
	if e != nil || reaped.Status != "partial" || reaped.Summary != product.InterruptedSummary || reaped.FinishedAt == nil {
		t.Fatal(reaped, e)
	}
	child, e := o.Repository.GetAnalysisAgent(ctx, agent.ID)
	if e != nil || child.Status != "error" || child.SessionID != nil || child.ResumeCount != 0 {
		t.Fatal(child, e)
	}
	after, e := f.manager.ListByWorkspace(ctx, f.session.WorkspaceID)
	if e != nil || len(after) != len(before) {
		t.Fatal("summarizer boot recovery started a provider", before, after, e)
	}
	if e := owner.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if e := owner.runtime.ReapOrphanedAgentsOnStartup(ctx); e == nil {
		t.Fatal("closed Product runtime admitted boot recovery")
	}
	if w := usageHostRequest(owner, http.MethodGet, "/api/v1/product/stories/"+story.ID, "", f.token); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestProductIndependentCloseRetainsAcceptedHTTPPublicationCommit(t *testing.T) {
	f, o := privateProductHost(t)
	ctx := context.Background()
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/rest/api/3/issue" {
			t.Error("unexpected publication", r.Method, r.URL.Path)
		}
		entered <- struct{}{}
		<-release
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"101","key":"PRJ-1"}`)
	}))
	defer peer.Close()
	defer unblock()
	if e := o.Secrets.Put("review-owned-publication-token", "private-token"); e != nil {
		t.Fatal(e)
	}
	account, e := o.Issues.CreateAccount(ctx, issues.NewIssueAccount{UserID: f.owner.ID, Provider: issues.Jira, Label: "Private", TokenRef: "review-owned-publication-token", BaseURL: peer.URL})
	if e != nil {
		t.Fatal(e)
	}
	owner, e := composeProduct(ctx, f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { unblock(); owner.Close(ctx) }()
	detail, e := owner.service.CreateDraft(ctx, f.session.WorkspaceID, f.owner.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = o.Repository.AddVersion(ctx, productrepo.NewVersion{StoryID: detail.Story.ID, Kind: "draft", Title: "Exact private", BodyMD: "Exact body", CreatedBy: f.owner.ID}); e != nil {
		t.Fatal(e)
	}
	_, _, reviewed, e := owner.service.PublicationSnapshot(ctx, detail.Story.ID)
	if e != nil {
		t.Fatal(e)
	}
	body, e := json.Marshal(product.PublishAsStoryRequest{AccountID: account.ID, ProjectKey: "PRJ", IssueType: "Story", ReviewedAccountURL: &account.BaseURL, ReviewedContent: &reviewed})
	if e != nil {
		t.Fatal(e)
	}
	request := httptest.NewRequest("POST", "/api/v1/product/stories/"+detail.Story.ID+"/publish-as-story", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+f.token)
	httpDone := make(chan struct{})
	go func() { owner.ServeHTTP(httptest.NewRecorder(), request); close(httpDone) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("actual HTTP publication never reached peer")
	}
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if e := owner.Close(short); e == nil {
		t.Fatal("Close released accepted publication before remote commit")
	}
	unblock()
	joined, cancelJoin := context.WithTimeout(ctx, 2*time.Second)
	defer cancelJoin()
	if e := owner.Close(joined); e != nil {
		t.Fatal(e)
	}
	select {
	case <-httpDone:
	default:
		t.Fatal("accepted HTTP callback not joined")
	}
	story, e := o.Repository.GetStory(ctx, detail.Story.ID)
	if e != nil || story.SourceKind != "jira" {
		t.Fatal("accepted publication not recorded after shutdown", story, e)
	}
}

func TestProductIndependentAuthenticationPrecedesBodyExtraction(t *testing.T) {
	f, o := privateProductHost(t)
	owner, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close(context.Background())
	body := &productReviewBlockedBody{entered: make(chan struct{}), closed: make(chan struct{})}
	defer body.Close()
	request := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/product/drafts", nil)
	request.Body = body
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { owner.ServeHTTP(response, request); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("unauthenticated request was blocked in body extraction")
	}
	if response.Code != 401 {
		t.Fatal(response.Code, response.Body.String())
	}
	select {
	case <-body.entered:
		t.Fatal("unauthenticated request read the body")
	default:
	}
}
