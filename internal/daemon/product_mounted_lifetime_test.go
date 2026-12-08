package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

func TestIntegratedProductMountedCallerCancelStillJoinsCommitOnClose(t *testing.T) {
	f, token, ws := productMountedFixture(t)
	d := productMountedDraft(t, f, token, ws)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/rest/api/3/issue" {
			t.Errorf("unexpected private publication %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		close(entered)
		<-release
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		fmt.Fprint(w, `{"id":"private-101","key":"MOUNT-1"}`)
	}))
	defer func() { unblock(); peer.Close() }()
	a, e := issues.NewRepository(f.store).CreateAccount(context.Background(), issues.NewIssueAccount{UserID: d.Story.CreatedBy, Provider: issues.Jira, Label: "Mounted private publication", Email: "private@example.invalid", TokenRef: "product-mounted-private-token", BaseURL: peer.URL})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.options.Secrets.Put(a.TokenRef, "synthetic-private-token"); e != nil {
		t.Fatal(e)
	}
	var version *string
	body := ""
	if d.Source != nil {
		version = &d.Source.ID
		body = d.Source.BodyMD
	}
	sum := sha256.Sum256([]byte(body))
	review := product.ReviewedContent{VersionID: version, BodySHA256: hex.EncodeToString(sum[:]), Title: d.Story.Title, SourceKind: d.Story.SourceKind, URL: d.Story.URL}
	raw, e := json.Marshal(product.PublishAsStoryRequest{AccountID: a.ID, ProjectKey: "MOUNT", IssueType: "Story", ReviewedContent: &review})
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/product/stories/"+d.Story.ID+"/publish-as-story", strings.NewReader(string(raw))).WithContext(ctx)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:32123"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	waiter := make(chan struct{})
	go func() { defer close(waiter); f.app.handler.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("actual mounted private publication not admitted")
	}
	cancel()
	select {
	case <-waiter:
	case <-time.After(time.Second):
		t.Fatal("caller cancellation did not release HTTP waiter")
	}
	started, closed := make(chan struct{}), make(chan struct{})
	go func() { close(started); f.app.Close(); close(closed) }()
	<-started
	select {
	case <-closed:
		t.Fatal("application released accepted publication before private response/local binding")
	case <-time.After(50 * time.Millisecond):
	}
	unblock()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("application failed to join accepted publication")
	}
	repo := productrepo.New(f.store)
	story, e := repo.GetStory(context.Background(), d.Story.ID)
	if e != nil || story.SourceKind != "jira" || story.SourceKey != "MOUNT-1" || story.URL != peer.URL+"/browse/MOUNT-1" {
		t.Fatal("accepted remote issue lost local binding", story, e)
	}
	events, e := repo.ListEvents(context.Background(), story.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	found := false
	for _, v := range events {
		if v.Kind == "published_story" {
			found = true
		}
	}
	if !found {
		t.Fatal("accepted publication event missing after app join")
	}
}
