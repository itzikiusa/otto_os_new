package modelcatalog

import (
	"context"
	"errors"
	"otto/internal/chronotime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSourceChainLazyPreservesLastGoodAndFailureStatus(t *testing.T) {
	r := repo(t)
	c := context.Background()
	calls := []string{}
	s, e := New(c, r.store, Options{Probe: func(context.Context) ([]Pair, error) {
		calls = append(calls, "cli")
		return pairs("gemini-fixture"), nil
	}, FetchText: func(_ context.Context, u string) (string, error) {
		calls = append(calls, u)
		return "", errors.New("private unavailable")
	}})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	p := "agy"
	v, e := s.Refresh(c, &p)
	if e != nil || len(calls) != 1 || calls[0] != "cli" || len(v.Providers[p].Models) != 1 {
		t.Fatal(v, calls, e)
	}
	s.options.Probe = func(context.Context) ([]Pair, error) { return nil, errors.New("private cli fail") }
	v, e = s.Refresh(c, &p)
	if e != nil || len(v.Providers[p].Models) != 1 || v.Providers[p].LastError == nil || !strings.Contains(*v.Providers[p].LastError, "cli: private cli fail; scrape:") {
		t.Fatal(v, e)
	}
	s.options.FetchText = func(_ context.Context, u string) (string, error) {
		if strings.Contains(u, "models.dev") {
			return `{"google":{"models":{"gemini-fallback":{"name":"Actual fallback"}}}}`, nil
		}
		return "", errors.New("private docs fail")
	}
	v, e = s.Refresh(c, &p)
	if e != nil || v.Providers[p].LastError != nil || v.Providers[p].Models[0].ID != "gemini-fallback" || v.Providers[p].Models[0].Source != "catalog" {
		t.Fatal(v, e)
	}
}
func TestGroupManualStalenessAndNewestLexicalTimestamp(t *testing.T) {
	r := repo(t)
	c := context.Background()
	now, _ := chronotime.ParseRFC3339("2026-10-24T12:00:00Z")
	s, e := New(c, r.store, Options{Now: func() chronotime.Time { return now }})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = r.AddManual(c, "custom", "alias", "Alias", ""); e != nil {
		t.Fatal(e)
	}
	if e = r.UpsertBatch(c, "claude", "scrape", pairs("claude-fixture")); e != nil {
		t.Fatal(e)
	}
	_, e = r.store.Writer.Exec("UPDATE provider_models SET fetched_at='2026-10-23T12:00:00Z' WHERE provider='claude'")
	if e != nil {
		t.Fatal(e)
	}
	v, e := s.Payload(c)
	if e != nil || len(v.Providers) != 4 || v.Providers["claude"].Stale || !v.Providers["custom"].Stale || v.Providers["custom"].FetchedAt != nil || len(v.Providers["codex"].Models) != 0 {
		t.Fatal(v, e)
	}
	_, e = r.store.Writer.Exec("UPDATE provider_models SET fetched_at='2026-10-23T11:59:59Z' WHERE provider='claude'")
	if e != nil {
		t.Fatal(e)
	}
	v, e = s.Payload(c)
	if e != nil || !v.Providers["claude"].Stale {
		t.Fatal(v, e)
	}
}
func TestOwnedRefresherSourceCadenceAndCloseJoin(t *testing.T) {
	r := repo(t)
	c := context.Background()
	waits := make(chan time.Duration, 4)
	release := make(chan struct{})
	entered := make(chan struct{})
	var once sync.Once
	s, e := New(c, r.store, Options{Wait: func(ctx context.Context, d time.Duration) bool {
		waits <- d
		select {
		case <-release:
			return ctx.Err() == nil
		case <-ctx.Done():
			return false
		}
	}, FetchText: func(ctx context.Context, _ string) (string, error) {
		once.Do(func() { close(entered) })
		<-ctx.Done()
		return "", ctx.Err()
	}, Probe: func(ctx context.Context) ([]Pair, error) { return nil, ctx.Err() }})
	if e != nil {
		t.Fatal(e)
	}
	select {
	case <-waits:
		t.Fatal("constructor activated refresher")
	default:
	}
	if e = s.Start(c); e != nil {
		t.Fatal(e)
	}
	if d := <-waits; d != 10*time.Second {
		t.Fatal(d)
	}
	close(release)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("actual injected fetch not entered")
	}
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close did not cancel and join fetch")
	}
	if _, e = s.Payload(c); e == nil {
		t.Fatal("closed admission")
	}
	if e = r.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed state closed", e)
	}
}

func TestOwnedRefresherKeepsHourlySleepAfterCompletedPass(t *testing.T) {
	r := repo(t)
	c := context.Background()
	calls := make(chan time.Duration, 2)
	release := make(chan struct{}, 1)
	s, e := New(c, r.store, Options{Wait: func(ctx context.Context, d time.Duration) bool {
		calls <- d
		select {
		case <-release:
			return ctx.Err() == nil
		case <-ctx.Done():
			return false
		}
	}, Probe: func(context.Context) ([]Pair, error) { return pairs("gemini-cli"), nil }, FetchText: func(context.Context, string) (string, error) { return "claude-opus-5 <code>gpt-5.4</code>", nil }})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = s.Start(c); e != nil {
		t.Fatal(e)
	}
	if d := <-calls; d != 10*time.Second {
		t.Fatal(d)
	}
	release <- struct{}{}
	select {
	case d := <-calls:
		if d != time.Hour {
			t.Fatal(d)
		}
	case <-time.After(time.Second):
		t.Fatal("completed pass did not reach source hourly sleep")
	}
	v, e := s.Payload(c)
	if e != nil || len(v.Providers["claude"].Models) != 1 || len(v.Providers["codex"].Models) != 1 || len(v.Providers["agy"].Models) != 1 {
		t.Fatal(v, e)
	}
}
