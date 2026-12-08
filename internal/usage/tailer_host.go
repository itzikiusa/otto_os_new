package usage

import (
	"context"
	"otto/internal/core"
	"otto/internal/sessionsrepo"
	"otto/internal/transcript"
	"otto/internal/usage/tailer"
	"sync"
)

// TailerOptions selects source transcript roots explicitly. No process HOME or
// environment is read by this composition seam; production boot passes them.
type TailerOptions struct {
	Clock             tailer.Clock
	Home              string
	RootsEnv          transcript.RootsEnv
	GrokHome, AGYData *string
	WatchFactory      tailer.WatchFactory
}
type ownedTailer struct {
	handle *tailer.Handle
	cancel context.CancelFunc
	stop   func() bool
}
type tailerOwnership struct {
	mu    sync.Mutex
	child *ownedTailer
}

// StartTailer binds the actual repository directly to this Engine's one durable
// journal. Reinit replaces the sidecar, never this tailer or its checkpoint.
func (e *Engine) StartTailer(ctx context.Context, repo *sessionsrepo.Repo, options TailerOptions) (*tailer.Handle, error) {
	if repo == nil || options.Home == "" || e.ctx == nil {
		return nil, internal("usage tailer requires engine, repository and explicit home", nil)
	}
	e.tailer.mu.Lock()
	defer e.tailer.mu.Unlock()
	e.mu.RLock()
	closing := e.closed || e.closing
	e.mu.RUnlock()
	if closing {
		return nil, core.Error{Kind: core.Conflict, Detail: "usage engine closing"}
	}
	if e.tailer.child != nil {
		return nil, core.Error{Kind: core.Conflict, Detail: "usage tailer already started"}
	}
	lifetime, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(e.ctx, cancel)
	worker := tailer.New(tailer.Options{Clock: options.Clock, Sink: e, Sessions: repo, Home: options.Home, DataDir: e.dir, RootsEnv: options.RootsEnv, GrokHome: options.GrokHome, AGYData: options.AGYData, Generation: sessionsrepo.AttributionGeneration, WatchFactory: options.WatchFactory})
	handle := worker.Start(lifetime)
	e.tailer.child = &ownedTailer{handle, cancel, stop}
	return handle, nil
}
func (e *Engine) closeTailer() {
	e.tailer.mu.Lock()
	child := e.tailer.child
	e.tailer.mu.Unlock()
	if child == nil {
		return
	}
	_ = child.handle.Close()
	child.stop()
	child.cancel()
}
