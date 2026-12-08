//go:build !otto_git_plugin_only

package runwithotto

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/review"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type reviewRunBody struct {
	entered, closed     chan struct{}
	readOnce, closeOnce sync.Once
}

func (b *reviewRunBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.entered) })
	<-b.closed
	return 0, io.EOF
}
func (b *reviewRunBody) Close() error { b.closeOnce.Do(func() { close(b.closed) }); return nil }

// This exercises the concrete shared Runtime graph and actual SQLite/auth/grants
// without invoking an agent stage or an installed executable.
func TestReviewRuntimeCloseJoinsAdmittedHTTPBody(t *testing.T) {
	runtime, run := completeRunFixture(t, filepath.Join(t.TempDir(), "must-never-execute"))
	store := runtime.o.Service.o.Store
	user, e := identity.New(store).Create(context.Background(), "review-run-owner", "unused", "Review", true)
	if e != nil {
		t.Fatal(e)
	}
	tokens := auth.New(store)
	token, e := tokens.Issue(context.Background(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	grants := access.NewGrantsRepo(store)
	handler, e := NewHTTP(HTTPOptions{Runtime: runtime, Resolve: func(req *http.Request) (auth.Context, error) {
		return tokens.Authenticate(req.Context(), strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(req *http.Request, a auth.Context, _ string) error {
		return grants.CheckGlobal(req.Context(), a.EffectiveUser, access.RunWithOtto, access.Edit, "requires run_with_otto:edit")
	}})
	if e != nil {
		t.Fatal(e)
	}
	body := &reviewRunBody{entered: make(chan struct{}), closed: make(chan struct{})}
	req := httptest.NewRequest("POST", "http://localhost/api/v1/runs/"+run.ID+"/approve", body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	handlerDone := make(chan struct{})
	go func() { defer close(handlerDone); handler.ServeHTTP(httptest.NewRecorder(), req) }()
	closeDone := make(chan struct{})
	closeStarted := false
	defer func() {
		_ = body.Close()
		runtime.Close()
		<-handlerDone
		if closeStarted {
			<-closeDone
		}
	}()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("actual body not admitted")
	}
	closeStarted = true
	go func() { defer close(closeDone); runtime.Close() }()
	select {
	case <-closeDone:
	case <-time.After(250 * time.Millisecond):
		t.Fatal("Runtime.Close cannot interrupt admitted request body without ResponseWriter deadlines")
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("Runtime.Close returned without closing owned body")
	}
	select {
	case <-handlerDone:
	default:
		t.Fatal("Runtime.Close returned before handler joined")
	}
}

// A parent's canceled lifetime may finish the review-wait stage before the host
// calls Close. Retiring its in-flight claim must not lose the recorded child
// cleanup obligation. The real review owner has no sessions/processes here.
func TestReviewRuntimeCloseRetainsChildAfterCanceledStageRetires(t *testing.T) {
	runtime, run := completeRunFixture(t, filepath.Join(t.TempDir(), "must-never-execute"))
	ctx := context.Background()
	repo, e := runtime.o.Service.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: run.WorkspaceID, Name: "private child owner", Path: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	child, e := runtime.reviews.CreateReview(ctx, repo.ID, 0)
	if e != nil {
		t.Fatal(e)
	}
	if e = runtime.o.Service.repo.SetFields(ctx, run.ID, Patch{RepoID: &repo.ID, ReviewID: &child.ID}); e != nil {
		t.Fatal(e)
	}
	if e = runtime.o.Service.repo.SetStatus(ctx, run.ID, StatusReviewing); e != nil {
		t.Fatal(e)
	}
	stage, done, e := runtime.admit(ctx)
	if e != nil {
		t.Fatal(e)
	}
	_, retire, ok := runtime.engine.claim(run.ID)
	if !ok {
		t.Fatal("claim not admitted")
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer done()
		defer retire()
		_, _, _, _ = runtime.pollReview(stage, child.ID, 3600)
	}()
	runtime.cancel()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("canceled review wait did not retire")
	}
	if runtime.engine.IsInflight(run.ID) {
		t.Fatal("retired claim remained in flight")
	}
	runtime.Close()
	got, e := runtime.reviews.GetReview(ctx, child.ID)
	if e != nil {
		t.Fatal(e)
	}
	if got.Status != review.ReviewCancelled {
		t.Fatalf("Close forgot previously admitted child's teardown after canceled claim retired: %s", got.Status)
	}
}
