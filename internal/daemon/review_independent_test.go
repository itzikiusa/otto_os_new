//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"io"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"otto/internal/gitservice"
	"otto/internal/state"
	"otto/internal/usage/budget"
)

func TestIndependentReviewHostRejectsForeignStateAuthorities(t *testing.T) {
	f := newReviewHostFixture(t)
	other, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "other.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	foreignBudget, err := budget.New(other, f.options.Usage.engine)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"git", "budget"} {
		t.Run(kind, func(t *testing.T) {
			options := f.options
			if kind == "git" {
				options.Git = gitservice.NewStore(other)
			} else {
				// An actual budget service can read foreign configuration while the same
				// concrete Engine supplies spend. It must not cross the selected host state.
				borrowed := usageRuntime{engine: f.options.Usage.engine, budgets: foreignBudget, ctx: f.options.Usage.ctx}
				options.Usage = &borrowed
			}
			owner, err := composeReview(f.ctx, f.store, f.tokens, f.policy, f.manager, f.providers, f.bus, options)
			if owner != nil {
				defer owner.Close()
			}
			if err == nil || owner != nil {
				t.Fatalf("%s foreign state authority accepted: owner=%v error=%v", kind, owner != nil, err)
			}
		})
	}
}

type independentReviewJoinBody struct {
	readEntered, readReleased, closeEntered, closeReleased chan struct{}
	readOnce, closeOnce                                    sync.Once
}

func (b *independentReviewJoinBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.readEntered) })
	<-b.readReleased
	return 0, io.ErrClosedPipe
}
func (b *independentReviewJoinBody) Close() error {
	b.closeOnce.Do(func() { close(b.closeEntered); close(b.readReleased) })
	<-b.closeReleased
	return nil
}
func TestIndependentReviewHostJoinsOriginalBodyCloseAndPreservesBorrowedStore(t *testing.T) {
	f := newReviewHostFixture(t)
	b := &independentReviewJoinBody{readEntered: make(chan struct{}), readReleased: make(chan struct{}), closeEntered: make(chan struct{}), closeReleased: make(chan struct{})}
	var release sync.Once
	releaseBody := func() { release.Do(func() { close(b.closeReleased) }) }
	defer releaseBody()
	request := httptest.NewRequest("PUT", "/api/v1/settings/pr-review", nil)
	request.Body = b
	request.Header.Set("Authorization", "Bearer "+f.token)
	request.Header.Set("Content-Type", "application/json")
	served := make(chan struct{})
	go func() { defer close(served); f.owner.ServeHTTP(httptest.NewRecorder(), request) }()
	select {
	case <-b.readEntered:
	case <-time.After(time.Second):
		t.Fatal("actual typed Read not reached")
	}
	closed := make(chan error, 1)
	go func() { closed <- f.owner.Close() }()
	select {
	case <-b.closeEntered:
	case <-time.After(time.Second):
		t.Fatal("original Close not entered")
	}
	select {
	case e := <-closed:
		t.Fatalf("Close returned before callback join: %v", e)
	case <-time.After(40 * time.Millisecond):
	}
	releaseBody()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not join")
	}
	select {
	case <-served:
	case <-time.After(time.Second):
		t.Fatal("HTTP worker not joined")
	}
	var one int
	if err := f.store.Reader.QueryRowContext(context.Background(), "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatal("borrowed Store closed", one, err)
	}
	untouched := newIssuesReviewBody()
	defer untouched.Close()
	rejected := httptest.NewRequest("PUT", "/api/v1/settings/pr-review", nil)
	rejected.Body = untouched
	response := httptest.NewRecorder()
	f.owner.ServeHTTP(response, rejected)
	if response.Code != 503 {
		t.Fatal(response.Code)
	}
	assertIssuesReviewBodyUntouched(t, untouched)
}
