package gitservice

import (
	"context"
	"otto/internal/core"
	"sync"
)

// Only abort owns a cancellation-independent cleanup lifetime. Ordinary writes
// retain their original lifecycle cancellation. The original service admits and
// joins the whole cleanup, including its child command/process cleanup, so Close
// cannot return while this bounded back-out is still using the repository.
func (g *LocalGit) beginAbortCleanup(request context.Context) (*LocalGit, context.Context, func(), error) {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil, nil, nil, core.Error{Kind: core.Upstream, Detail: "git service is shutting down"}
	}
	g.commands.Add(1)
	g.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(request), g.options.LocalTimeout)
	options := g.options
	options.Lifecycle = ctx
	cleanup := New(g.path, options)
	var once sync.Once
	release := func() { once.Do(func() { cancel(); cleanup.Close(); g.commands.Done() }) }
	return cleanup, ctx, release, nil
}
