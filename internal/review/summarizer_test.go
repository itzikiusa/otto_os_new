package review

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSourceSummarizerPublishesAndStopsEachProvider(t *testing.T) {
	for _, p := range []string{"", "claude", "codex", "agy"} {
		t.Run(p, func(t *testing.T) {
			a, e := NewSummarizerAttempt(t.TempDir(), p, " chosen-model ")
			must(t, e)
			defer a.Close()
			want := p
			if p == "" {
				want = "claude"
			}
			if a.Provider != want {
				t.Fatal(a.Provider)
			}
			if v, _ := a.Meta.Get("model"); v != "chosen-model" {
				t.Fatal(v)
			}
			for k, w := range map[string]any{"read_only": true, "project_settings": false} {
				if v, _ := a.Meta.Get(k); v != w {
					t.Fatal(k, v)
				}
			}
			var mu sync.Mutex
			events := []string{}
			finish := make(chan struct{})
			turn := func(ctx context.Context, ready func(string)) (string, error) {
				ready("session")
				select {
				case <-finish:
					return "[]", nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			result, e := DriveSummarizer(context.Background(), time.Second, turn, func(_ context.Context, id string) error {
				mu.Lock()
				events = append(events, "published "+id)
				mu.Unlock()
				close(finish)
				return nil
			}, func(_ context.Context, id string) { mu.Lock(); events = append(events, "stopped "+id); mu.Unlock() })
			must(t, e)
			if result != "[]" || strings.Join(events, ",") != "published session,stopped session" {
				t.Fatal(result, events)
			}
		})
	}
}
func TestSourceSummarizerCancelTimeoutAndErrorsReleasePublishedSession(t *testing.T) {
	for _, mode := range []string{"timeout", "cancel", "error", "publish-error"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stopped := []string{}
			turn := func(ctx context.Context, ready func(string)) (string, error) {
				ready("session")
				if mode == "error" {
					return "", errors.New("provider failed")
				}
				<-ctx.Done()
				return "", ctx.Err()
			}
			budget := time.Second
			if mode == "timeout" {
				budget = 10 * time.Millisecond
			}
			_, e := DriveSummarizer(ctx, budget, turn, func(_ context.Context, id string) error {
				if mode == "cancel" {
					cancel()
				}
				if mode == "publish-error" {
					return errors.New("DB failed")
				}
				return nil
			}, func(_ context.Context, id string) { stopped = append(stopped, id) })
			if e == nil || strings.Join(stopped, ",") != "session" {
				t.Fatal(e, stopped)
			}
		})
	}
}
func TestSourceSummarizerArtifactsIsolatedAndStrictCompletion(t *testing.T) {
	dir := t.TempDir()
	a, e := NewSummarizerAttempt(dir, "codex", "")
	must(t, e)
	defer a.Close()
	b, e := NewSummarizerAttempt(dir, "codex", "")
	must(t, e)
	defer b.Close()
	if a.ResultPath() == b.ResultPath() {
		t.Fatal("collision")
	}
	must(t, os.WriteFile(a.ResultPath(), []byte(`[{"body":"old"}]`), 0600))
	if _, e = os.ReadFile(b.ResultPath()); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	must(t, os.WriteFile(b.ResultPath(), []byte(`[{"body":"partial"}`), 0600))
	raw, e := os.ReadFile(b.ResultPath())
	must(t, e)
	if ValidSummaryResult(string(raw)) {
		t.Fatal("partial complete")
	}
	must(t, os.WriteFile(b.TemporaryPath(), []byte(`[{"body":"fresh"}]`), 0600))
	must(t, os.Rename(b.TemporaryPath(), b.ResultPath()))
	raw, e = os.ReadFile(b.ResultPath())
	must(t, e)
	if !ValidSummaryResult(string(raw)) || ValidSummaryResult(`[{"title":"no body"}]`) || ValidSummaryResult(`{"body":"not an array"}`) || !ValidSummaryResult("[]") {
		t.Fatal(string(raw))
	}
	prompt := a.Prompt("source prompt")
	if !strings.Contains(prompt, a.ResultPath()) || !strings.Contains(prompt, a.TemporaryPath()) || !strings.Contains(prompt, "final file is the completion signal") {
		t.Fatal(prompt)
	}
}
func TestSummarizerDeadlineJoinsItsAcceptedWorkerBeforeArtifactCleanup(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	unblock := make(chan struct{})
	joined := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, e := DriveSummarizer(context.Background(), 5*time.Millisecond, func(ctx context.Context, ready func(string)) (string, error) {
			ready("s")
			close(started)
			<-ctx.Done()
			close(canceled)
			<-unblock
			close(joined)
			return "", ctx.Err()
		}, func(context.Context, string) error { return nil }, func(context.Context, string) {})
		done <- e
	}()
	<-started
	<-canceled
	select {
	case <-done:
		t.Fatal("returned before accepted worker joined")
	default:
	}
	close(unblock)
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("timeout success")
		}
	case <-time.After(time.Second):
		t.Fatal("join hung")
	}
	select {
	case <-joined:
	default:
		t.Fatal("missing join")
	}
}
