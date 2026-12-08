package producthttp

import (
	"context"
	"net/http/httptest"
	"otto/internal/product"
	"testing"
	"time"
)

func deletionFixture(t *testing.T) fixture {
	t.Helper()
	f := privateFixture(t)
	d, e := product.NewStoryDeleter(product.DeletionOptions{Store: f.store, Repository: f.repo, Attachments: f.repo, WithoutSessions: true})
	if e != nil {
		t.Fatal(e)
	}
	o := f.h.o
	o.Deleter = d
	f.h, e = New(o)
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func TestSourceDeletingStoryWaitsForCancelledStudioPublicationToDrain(t *testing.T) {
	t.Parallel()
	f := deletionFixture(t)
	ctx := context.Background()
	turn, e := product.ClaimStoryTurn(ctx, "ours")
	if e != nil {
		t.Fatal(e)
	}
	defer turn.Close()
	cancelled := product.StoryCancellation("ours")
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- f.req(t, "alice", "DELETE", "/api/v1/product/stories/ours") }()
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("delete did not cancel studio")
	}
	select {
	case <-done:
		t.Fatal("deletion finished before owner release")
	default:
	}
	if _, e = f.repo.GetStory(ctx, "ours"); e != nil {
		t.Fatal("no deletion before publication owner releases", e)
	}
	turn.Close()
	var response *httptest.ResponseRecorder
	select {
	case response = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("delete did not join")
	}
	if response.Code != 204 {
		t.Fatal(response.Code, response.Body.String())
	}
	if _, e = f.repo.GetStory(ctx, "ours"); e == nil {
		t.Fatal("story survived")
	}
}
func TestStoryDeleteUsesOwningWorkspaceBeforeCancellation(t *testing.T) {
	t.Parallel()
	f := deletionFixture(t)
	for _, who := range []string{"view", "bob"} {
		if w := f.req(t, who, "DELETE", "/api/v1/product/stories/ours"); w.Code != 403 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if _, e := f.repo.GetStory(context.Background(), "ours"); e != nil {
		t.Fatal(e)
	}
}
