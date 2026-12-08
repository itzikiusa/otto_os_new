package improve

import (
	"context"
	"errors"
	"sync"

	"otto/internal/core"
	"otto/internal/sessionsrepo"
	"otto/internal/transcript"
)

// Feedback is the actual existing producer/file/lease authority. Roots is an
// explicitly captured transcript environment; constructors discover no profiles
// and start neither a scheduler nor an installed provider.
type EngineOptions struct {
	Feedback *FeedbackService
	Roots    transcript.RootsEnv
}
type Engine struct {
	*FeedbackService
	sessions *sessionsrepo.Repo
	roots    transcript.RootsEnv
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	tasks    sync.WaitGroup
	done     chan struct{}
}

func NewEngine(parent context.Context, o EngineOptions) (*Engine, error) {
	if parent == nil || o.Feedback == nil || o.Feedback.o.Store == nil || o.Feedback.o.Store.Reader == nil || o.Feedback.o.Store.Writer == nil || o.Feedback.o.Events == nil || nilProducer(o.Feedback.o.Producer) || o.Feedback.workspaces == nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "improvement engine requires actual lifetime and constructed feedback authority"}
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	if o.Roots.CodexHome != nil {
		home := *o.Roots.CodexHome
		o.Roots.CodexHome = &home
	}
	ctx, cancel := context.WithCancel(parent)
	return &Engine{FeedbackService: o.Feedback, sessions: sessionsrepo.New(o.Feedback.o.Store), roots: o.Roots, ctx: ctx, cancel: cancel}, nil
}
func (e *Engine) admit(ctx context.Context) (context.Context, func(), error) {
	e.mu.Lock()
	if e.closed || e.ctx.Err() != nil {
		e.mu.Unlock()
		return nil, nil, errors.New("improvement engine closed")
	}
	e.tasks.Add(1)
	e.mu.Unlock()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(e.ctx, cancel)
	return owned, func() { stop(); cancel(); e.tasks.Done() }, nil
}
func (e *Engine) Close(ctx context.Context) error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	if !e.closed {
		e.closed = true
		e.cancel()
		e.done = make(chan struct{})
		go func() { e.tasks.Wait(); close(e.done) }()
	}
	done := e.done
	e.mu.Unlock()
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (e *Engine) GetEdit(ctx context.Context, id string) (Edit, error) {
	ctx, done, x := e.admit(ctx)
	if x != nil {
		return Edit{}, x
	}
	defer done()
	r, x := e.repo.getEdit(ctx, id)
	return publicEdit(r), x
}
