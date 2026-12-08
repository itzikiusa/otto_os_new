package selfcall

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/core"
	"otto/internal/mcp/outward"
	"strings"
	"time"
)

// ExecutorOptions borrows the daemon's single credential cache and shared HTTP
// client. Composition supplies the source-equivalent pooled transport; this
// layer never constructs a default transport or silently retries delivery.
type ExecutorOptions struct {
	Cache   *Cache
	Client  *http.Client
	BaseURL string
}
type Executor struct {
	cache             *Cache
	client            *http.Client
	baseRaw, baseSend string
}

func NewExecutor(options ExecutorOptions) (*Executor, error) {
	if options.Cache == nil || options.Client == nil || options.BaseURL == "" {
		return nil, errors.New("self-call executor requires actual cache, host client and daemon base URL")
	}
	return &Executor{cache: options.Cache, client: options.Client, baseRaw: options.BaseURL, baseSend: strings.TrimRight(options.BaseURL, "/")}, nil
}

// Execute uses the caller's effective-user credential class selected by the
// governed runtime. It retains its cache lease through all reads, including an
// upsert's masked verification read. Final authority remains the real endpoint.
func (e *Executor) Execute(ctx context.Context, user, tool string, args any, session *string) (any, error) {
	return e.executeBudget(ctx, user, tool, args, session, outward.CallTimeout(tool, args))
}
func (e *Executor) executeBudget(ctx context.Context, user, tool string, args any, session *string, budget time.Duration) (any, error) {
	lease, err := e.cache.Lease(ctx, e.baseRaw, user, LabelExec, session)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	callCtx, cancel := context.WithTimeout(ctx, budget)
	stop := context.AfterFunc(e.cache.ctx, cancel)
	defer func() { stop(); cancel() }()
	if e.cache.ctx.Err() != nil {
		cancel()
	}
	var result any
	if tool == "api_upsert_request" {
		result, err = UpsertRequestPreserving(callCtx, e.client, e.baseSend, lease.Token(), args)
	} else {
		result, err = RunTool(callCtx, e.client, e.baseSend, lease.Token(), tool, args)
	}
	if errors.Is(callCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil && e.cache.ctx.Err() == nil {
		return nil, core.Error{Kind: core.Upstream, Detail: outward.TimeoutError(tool, args, budget)}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if e.cache.ctx.Err() != nil {
		return nil, e.cache.ctx.Err()
	}
	return result, err
}
