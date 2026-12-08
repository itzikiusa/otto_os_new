package githttp

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Done notifies the fixture when a request reaches a cancellation select.
// A notification alone does not prove admission. The test checks the shared
// status flight's actual waiter count under the handler lock.
type statusWaiterContext struct {
	context.Context
	progress chan<- struct{}
}

func (c statusWaiterContext) Done() <-chan struct{} {
	select {
	case c.progress <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func TestConcurrentStatusSharesResultAndReportsMissForJoinedWalk(t *testing.T) {
	t.Parallel()
	for _, failure := range []bool{false, true} {
		t.Run(fmt.Sprint(failure), func(t *testing.T) {
			f := fixtureHTTP(t)
			repo := register(t, f)
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			counter := filepath.Join(dir, "calls")
			gate := filepath.Join(dir, "release")
			if output, err := exec.Command("mkfifo", "-m", "600", gate).CombinedOutput(); err != nil {
				t.Fatalf("create status gate: %v: %s", err, output)
			}
			// Keep a private reader/writer open so the release cannot block
			// even if the Git process has not reached its read yet.
			release, err := os.OpenFile(gate, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer release.Close()
			shim := filepath.Join(dir, "git-fixture")
			body := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = status ]; then echo status >> %q; IFS= read -r ready < %q || exit 125;", counter, gate)
			if failure {
				body += " echo 'fatal: fixture failed' >&2; exit 128;"
			}
			body += fmt.Sprintf(" fi\nexec %q \"$@\"\n", realGit)
			if err := os.WriteFile(shim, []byte(body), 0700); err != nil {
				t.Fatal(err)
			}
			f.handler.o.LocalOptions.GitBinary = shim
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			progress := make(chan struct{}, 1)
			requestContext := statusWaiterContext{Context: ctx, progress: progress}
			start := make(chan struct{})
			var jobs sync.WaitGroup
			defer func() {
				cancel()
				jobs.Wait()
			}()
			responses := make([]*httptest.ResponseRecorder, 5)
			for i := range responses {
				jobs.Add(1)
				go func(i int) {
					defer jobs.Done()
					<-start
					r := httptest.NewRequestWithContext(requestContext, "GET", "/api/v1/repos/"+repo.ID+"/status", nil)
					w := httptest.NewRecorder()
					f.handler.ServeHTTP(w, r)
					responses[i] = w
				}(i)
			}
			close(start)
			for {
				f.handler.mu.Lock()
				waiters := 0
				if entry := f.handler.status[repo.ID]; entry != nil && entry.running {
					waiters = entry.waiters
				}
				f.handler.mu.Unlock()
				if waiters == len(responses) {
					break
				}
				select {
				case <-progress:
				case <-ctx.Done():
					t.Fatalf("status walk has %d of %d waiters: %v", waiters, len(responses), ctx.Err())
				}
			}
			if _, err := release.WriteString("ready\n"); err != nil {
				t.Fatal(err)
			}
			jobs.Wait()
			want := 200
			if failure {
				want = 502
			}
			for _, response := range responses {
				if response.Code != want {
					t.Fatalf("status=%d %s", response.Code, response.Body.String())
				}
				if response.Body.String() != responses[0].Body.String() {
					t.Fatalf("joined status body differs: %s", response.Body.String())
				}
				if !failure && response.Header().Get("x-otto-status-cache") != "miss" {
					t.Fatalf("joined walk reported %q", response.Header().Get("x-otto-status-cache"))
				}
			}
			data, err := os.ReadFile(counter)
			if err != nil {
				t.Fatal(err)
			}
			if count := strings.Count(string(data), "status"); count != 1 {
				t.Fatalf("spawn count=%d failure=%v", count, failure)
			}
		})
	}
}

func TestImmutableDiffCacheUsesObjectIdentityAndLeavesWorkingDiffUncached(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	file := filepath.Join(f.root, "file")
	if err := os.WriteFile(file, []byte("first\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", ".")
	fixtureGit(t, f.root, "commit", "-m", "first")
	base := "/api/v1/repos/" + repo.ID + "/diff?target=commit:HEAD"
	first := request(t, f, "GET", base, "", "")
	second := request(t, f, "GET", base, "", "")
	if first.Code != 200 || second.Code != 200 || first.Header().Get("x-otto-diff-cache") != "miss" || second.Header().Get("x-otto-diff-cache") != "hit" {
		t.Fatalf("first=%d/%s second=%d/%s", first.Code, first.Header().Get("x-otto-diff-cache"), second.Code, second.Header().Get("x-otto-diff-cache"))
	}
	if first.Body.String() != second.Body.String() {
		t.Fatal("cache changed body")
	}
	if err := os.WriteFile(file, []byte("second\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "commit", "-am", "second")
	moved := request(t, f, "GET", base, "", "")
	if moved.Code != 200 || moved.Header().Get("x-otto-diff-cache") != "miss" || moved.Body.String() == first.Body.String() {
		t.Fatalf("moved=%d/%s %s", moved.Code, moved.Header().Get("x-otto-diff-cache"), moved.Body.String())
	}
	working := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/diff?target=working", "", "")
	if working.Code != 200 || working.Header().Get("x-otto-diff-cache") != "off" {
		t.Fatalf("working=%d/%s", working.Code, working.Header().Get("x-otto-diff-cache"))
	}
}

func TestDiffMemoBoundsEvictsLeastUsedAndSweepsIdle(t *testing.T) {
	m := newDiffMemo()
	m.maxBytes = 12
	m.maxEntry = 8
	m.maxEntries = 2
	m.put("a", []byte("1234"))
	m.put("b", []byte("1234"))
	m.put("huge", []byte("123456789"))
	if _, ok := m.slots["huge"]; ok {
		t.Fatal("oversized cached")
	}
	m.put("c", []byte("1234"))
	if _, ok := m.slots["a"]; ok {
		t.Fatal("oldest not evicted")
	}
	if m.total != 10 {
		t.Fatalf("bytes=%d", m.total)
	}
	m.sweep(time.Now().Add(11 * time.Minute))
	if m.total != 0 || len(m.slots) != 0 {
		t.Fatal("idle bytes retained")
	}
}
func TestDiffFlightAllWaitersCancelKillsWorkAndAllowsRetry(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	stopped := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, _, err := f.handler.diffBody(ctx, "fixture", func(ctx context.Context) ([]byte, error) {
			close(started)
			<-ctx.Done()
			close(stopped)
			return nil, ctx.Err()
		})
		result <- err
	}()
	<-started
	cancel()
	if err := <-result; err == nil {
		t.Fatal("cancel swallowed")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("abandoned flight left active")
	}
	body, tag, err := f.handler.diffBody(context.Background(), "fixture", func(context.Context) ([]byte, error) { return []byte("retry"), nil })
	if err != nil || tag != "miss" || string(body) != "retry" {
		t.Fatalf("retry=%s/%s/%v", body, tag, err)
	}
}

func TestStatusMetadataPrunesOnlyIdleSlotsAboveSourceSoftLimit(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	h := f.handler
	h.mu.Lock()
	for i := 0; i < 257; i++ {
		id := fmt.Sprint("old-", i)
		h.status[id] = &statusEntry{body: []byte("old")}
		h.generation[id] = 1
		h.statusDuration[id] = time.Second
		h.statusTouched[id] = time.Now().Add(-11 * time.Minute)
	}
	h.status["recent"] = &statusEntry{body: []byte("recent")}
	h.statusTouched["recent"] = time.Now()
	h.mu.Unlock()
	h.invalidate("new")
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.statusTouched) != 2 || h.status["recent"] == nil || len(h.generation) != 1 || len(h.statusDuration) != 0 {
		t.Fatalf("retention touched=%d status=%d generations=%d", len(h.statusTouched), len(h.status), len(h.generation))
	}
}
