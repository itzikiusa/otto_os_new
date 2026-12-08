package browserlive

import (
	"context"
	"testing"
	"time"
)

func TestLiveSessionProjectsOnlyHistoryControls(t *testing.T) {
	f := newSessionFixture(t)
	calls := 0
	s := sessionWithHooks(t, f, NoopHooks{}, SessionOptions{
		ProjectHistory: func(_ context.Context, index, count int64) (bool, bool, bool) {
			calls++
			if index != 1 || count != 3 {
				t.Errorf("worker received history position %d of %d", index, count)
			}
			return false, true, calls == 1
		},
	})

	s.refreshHistory()
	if info := s.Info(); calls != 1 || info.CanGoBack || !info.CanGoForward {
		t.Fatalf("worker controls did not reach session info: calls=%d back=%t forward=%t", calls, info.CanGoBack, info.CanGoForward)
	}
	if e := s.Navigate(context.Background(), NavBack, nil); e != nil {
		t.Fatal(e)
	}
	command := f.last("Page.navigateToHistoryEntry")
	params, _ := command["params"].(map[string]any)
	if calls != 1 || params["entryId"] != float64(1) {
		t.Fatalf("host did not navigate to the CDP history entry: %v", command)
	}
	s.refreshHistory()
	if info := s.Info(); calls != 2 || !info.CanGoBack || !info.CanGoForward {
		t.Fatalf("worker decline did not preserve native controls: calls=%d back=%t forward=%t", calls, info.CanGoBack, info.CanGoForward)
	}
}

func TestHistoryControlsIgnoreOlderWorkerCompletion(t *testing.T) {
	f := newSessionFixture(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	s := sessionWithHooks(t, f, NoopHooks{}, SessionOptions{
		ProjectHistory: func(ctx context.Context, index, _ int64) (bool, bool, bool) {
			if index == 1 {
				close(entered)
				select {
				case <-ctx.Done():
					return false, false, false
				case <-release:
				}
				return true, true, true
			}
			return false, true, true
		},
	})
	oldDone := make(chan struct{})
	go func() {
		defer close(oldDone)
		s.refreshHistory()
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("first history call did not enter the worker")
	}

	f.mu.Lock()
	f.history = map[string]any{"currentIndex": 0, "entries": []any{map[string]any{"id": 1}, map[string]any{"id": 2}}}
	f.mu.Unlock()
	s.refreshHistory()
	close(release)
	select {
	case <-oldDone:
	case <-time.After(time.Second):
		t.Fatal("first history call did not finish")
	}
	if info := s.Info(); info.CanGoBack || !info.CanGoForward {
		t.Fatalf("older worker reply overrode current controls: back=%t forward=%t", info.CanGoBack, info.CanGoForward)
	}
}
