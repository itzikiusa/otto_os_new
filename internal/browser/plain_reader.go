package browser

import (
	"context"
	"errors"
	"otto/internal/netguard"
	"otto/internal/sqlast"
	"sync"
)

var ErrReaderClosed = errors.New("browser reader is closed")

type PlainReaderOptions struct {
	Parser sqlast.HTMLParser
	Guard  *netguard.Guard
	Cache  *PageCache
}

// PlainReader is explicitly the source degraded fallback, not Lightpanda
// autodetection. Parser/cache are borrowed; only HTTP requests/client are owned.
type PlainReader struct {
	service  *Service
	queries  *QueryService
	fallback *Fallback
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	active   sync.WaitGroup
	once     sync.Once
}

func NewPlainReader(options PlainReaderOptions) (*PlainReader, error) {
	parser, err := NewParserExtractor(options.Parser)
	if err != nil {
		return nil, err
	}
	fallback, err := NewFallback(options.Guard, parser)
	if err != nil {
		return nil, err
	}
	service, err := NewService(fallback, fallback, options.Cache)
	if err != nil {
		fallback.Close()
		return nil, err
	}
	queries, err := NewQueryService(service, parser)
	if err != nil {
		fallback.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &PlainReader{service: service, queries: queries, fallback: fallback, ctx: ctx, cancel: cancel}, nil
}
func (r *PlainReader) operation(parent context.Context) (context.Context, func(), error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, nil, ErrReaderClosed
	}
	r.active.Add(1)
	r.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(r.ctx, cancel)
	return ctx, func() { stop(); cancel(); r.active.Done() }, nil
}
func (r *PlainReader) Page(ctx context.Context, url string) (Page, error) {
	ctx, release, err := r.operation(ctx)
	if err != nil {
		return Page{}, err
	}
	defer release()
	return r.service.Page(ctx, url)
}
func (r *PlainReader) PageShared(ctx context.Context, workspace, url string, fresh bool) (Page, error) {
	ctx, release, err := r.operation(ctx)
	if err != nil {
		return Page{}, err
	}
	defer release()
	return r.service.PageShared(ctx, workspace, url, fresh)
}
func (r *PlainReader) Query(ctx context.Context, url, selector string) ([]MatchedNode, error) {
	ctx, release, err := r.operation(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return r.queries.Query(ctx, url, selector)
}
func (r *PlainReader) QueryShared(ctx context.Context, workspace, url, selector string, fresh bool) ([]MatchedNode, error) {
	ctx, release, err := r.operation(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return r.queries.QueryShared(ctx, workspace, url, selector, fresh)
}
func (r *PlainReader) Close() error {
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.active.Wait()
		r.fallback.Close()
	})
	return nil
}
