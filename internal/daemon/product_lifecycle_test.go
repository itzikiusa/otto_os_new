package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/issues"
	"otto/internal/product"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProductHostCloseRetainsAcceptedRemotePublication(t *testing.T) {
	f, o := privateProductHost(t)
	r, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/rest/api/3/issue" {
			t.Error(req.URL.Path)
		}
		close(entered)
		<-release
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		io.WriteString(w, `{"id":"11","key":"OWN-1"}`)
	}))
	defer peer.Close()
	defer func() { unblock(); r.Close(context.Background()) }()
	a, e := o.Issues.CreateAccount(context.Background(), issues.NewIssueAccount{UserID: f.owner.ID, Provider: issues.Jira, Label: "private", Email: "test@example.invalid", TokenRef: "owned", BaseURL: peer.URL})
	if e != nil {
		t.Fatal(e)
	}
	if e = o.Secrets.Put("owned", "synthetic"); e != nil {
		t.Fatal(e)
	}
	d, e := r.service.CreateDraft(context.Background(), f.session.WorkspaceID, f.owner.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	_, _, snapshot, e := r.service.PublicationSnapshot(context.Background(), d.Story.ID)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(product.PublishAsStoryRequest{AccountID: a.ID, ProjectKey: "OWN", IssueType: "Story", ReviewedContent: &snapshot})
	if e != nil {
		t.Fatal(e)
	}
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response <- usageHostRequest(r, "POST", "/api/v1/product/stories/"+d.Story.ID+"/publish-as-story", string(raw), f.token)
	}()
	select {
	case <-entered:
	case w := <-response:
		t.Fatal("publication not admitted", w.Code, w.Body.String())
	case <-time.After(time.Second):
		t.Fatal("no publication")
	}
	cap, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if e = r.Close(cap); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("failed join lost accepted owner", e)
	}
	if w := usageHostRequest(r, "GET", "/api/v1/product/stories/"+d.Story.ID, "", f.token); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	unblock()
	if e = r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	<-response
	got, e := o.Repository.GetStory(context.Background(), d.Story.ID)
	if e != nil || got.SourceKind != "jira" || got.SourceKey != "OWN-1" {
		t.Fatal("accepted remote create was not recorded", got, e)
	}
}

type productHeldBody struct {
	entered, closing, released chan struct{}
	read, close                sync.Once
}

func (b *productHeldBody) Read([]byte) (int, error) {
	b.read.Do(func() { close(b.entered) })
	<-b.released
	return 0, io.ErrClosedPipe
}
func (b *productHeldBody) Close() error {
	b.close.Do(func() { close(b.closing) })
	<-b.released
	return nil
}
func TestProductHostCloseRetainsOriginalBodyCancellationCallback(t *testing.T) {
	f, o := privateProductHost(t)
	r, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	b := &productHeldBody{entered: make(chan struct{}), closing: make(chan struct{}), released: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(b.released) }) }
	defer func() { release(); r.Close(context.Background()) }()
	req := httptest.NewRequest("POST", "/api/v1/workspaces/"+f.session.WorkspaceID+"/product/drafts", strings.NewReader(""))
	req.Body = b
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() { defer close(done); r.ServeHTTP(httptest.NewRecorder(), req) }()
	<-b.entered
	cap, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if e = r.Close(cap); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	select {
	case <-b.closing:
	case <-time.After(time.Second):
		t.Fatal("original body not closed")
	}
	select {
	case <-done:
		t.Fatal("admission released before cancellation callback joined")
	default:
	}
	release()
	if e = r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	<-done
}
