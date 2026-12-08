package browser

import (
	"context"
	"errors"
	"otto/internal/netguard"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func handleOptions(t *testing.T) EngineHandleOptions {
	t.Helper()
	missing := t.TempDir() + "/missing-lightpanda"
	return EngineHandleOptions{ConfiguredBinary: &missing, DataDir: t.TempDir(), Parser: new(queryParser), Guard: &netguard.Guard{}, Paths: DiscoveryPaths{Env: []string{}, FixedBins: []string{}}}
}
func TestHandleConstructorLazyCapturedInputsAndBorrowedOwnership(t *testing.T) {
	o := handleOptions(t)
	p := o.Parser.(*queryParser)
	h, e := NewEngineHandle(o)
	if e != nil {
		t.Fatal(e)
	}
	if h.slot != nil {
		t.Fatal("constructor eagerly initialized")
	}
	if e = h.Close(); e != nil {
		t.Fatal(e)
	}
	if p.closed.Load() != 0 {
		t.Fatal("closed borrowed parser")
	}
	if _, e = h.PageShared(context.Background(), "w", "https://example.com", false); !errors.Is(e, ErrReaderClosed) {
		t.Fatal(e)
	}
	o = handleOptions(t)
	o.Paths.Env = nil
	if _, e = NewEngineHandle(o); e == nil {
		t.Fatal("missing captured environment accepted")
	}
}

type handleEngine struct {
	calls            atomic.Int32
	entered, release chan struct{}
	once             sync.Once
}

func (e *handleEngine) FetchPage(ctx context.Context, url string) (Page, error) {
	e.calls.Add(1)
	if e.entered != nil {
		e.once.Do(func() { close(e.entered) })
		select {
		case <-ctx.Done():
			return Page{}, context.Cause(ctx)
		case <-e.release:
		}
	}
	return Page{URL: url, HTML: "<p>x</p>", Markdown: "x", Engine: "fixture"}, nil
}
func (*handleEngine) Login(context.Context, string, string, string) (bool, error) { return true, nil }
func (*handleEngine) Name() string                                                { return "fixture" }
func (*handleEngine) Usable() bool                                                { return true }
func (*handleEngine) OwnsProcess() bool                                           { return true }
func ownedHandleFixture(t *testing.T, h *EngineHandle, e Engine, closed *atomic.Int32) *ownedBrowserService {
	t.Helper()
	s, err := NewService(e, e, h.cache)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := NewParserExtractor(h.options.Parser)
	q, _ := NewQueryService(s, p)
	return &ownedBrowserService{service: s, queries: q, close: func() error { closed.Add(1); return nil }}
}
func TestHandleIdleLeaseNoStopMidRenderAndCacheSurvivesRestart(t *testing.T) {
	h, err := NewEngineHandle(handleOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	now := time.Unix(100, 0)
	h.now = func() time.Time { return now }
	h.idleCheck = time.Hour
	e := &handleEngine{entered: make(chan struct{}), release: make(chan struct{})}
	var closed, starts atomic.Int32
	h.factory = func(context.Context) (*ownedBrowserService, error) {
		starts.Add(1)
		return ownedHandleFixture(t, h, e, &closed), nil
	}
	done := make(chan error, 1)
	go func() { _, err := h.PageShared(context.Background(), "w", "https://example.com", false); done <- err }()
	<-e.entered
	// Explicit future instant avoids racing a mutable fake clock with an active lease.
	if h.stopIfIdle(now.Add(16*time.Minute), 15*time.Minute) {
		t.Fatal("idle stopped held lease")
	}
	close(e.release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if !h.stopIfIdle(now.Add(16*time.Minute), 15*time.Minute) || closed.Load() != 1 {
		t.Fatal("idle not retired", closed.Load())
	}
	if _, err = h.PageShared(context.Background(), "w", "https://example.com", false); err != nil || starts.Load() != 2 || e.calls.Load() != 1 {
		t.Fatal("restart lost cache", err, starts.Load(), e.calls.Load())
	}
}
func TestHandleCloseCancelsAndJoinsLease(t *testing.T) {
	h, _ := NewEngineHandle(handleOptions(t))
	h.idleCheck = time.Hour
	e := &handleEngine{entered: make(chan struct{}), release: make(chan struct{})}
	var closed atomic.Int32
	h.factory = func(context.Context) (*ownedBrowserService, error) { return ownedHandleFixture(t, h, e, &closed), nil }
	done := make(chan error, 1)
	go func() { _, err := h.PageShared(context.Background(), "w", "https://example.com", false); done <- err }()
	<-e.entered
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	default:
		t.Fatal("Close returned before operation joined")
	}
	if closed.Load() != 1 {
		t.Fatal(closed.Load())
	}
}

func TestHandleCanceledCallerNeverStartsFactory(t *testing.T) {
	h, err := NewEngineHandle(handleOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	var starts atomic.Int32
	h.factory = func(context.Context) (*ownedBrowserService, error) {
		starts.Add(1)
		return nil, errors.New("must not initialize")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = h.PageShared(ctx, "w", "https://example.com", false); !errors.Is(err, context.Canceled) || starts.Load() != 0 {
		t.Fatal(err, starts.Load())
	}
}
