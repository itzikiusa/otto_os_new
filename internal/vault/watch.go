package vault

import (
	"context"
	"errors"
	"os"
	"otto/internal/core"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const watchDebounce = 300 * time.Millisecond
const watchMaxBurst = time.Second
const watchMaxPaths = 256
const watchQueueSize = 16
const watchedStaleSeconds int64 = 600

type watchTouch struct {
	paths  []string
	rescan bool
}
type vaultWatch struct {
	healthy     atomic.Bool
	overflow    atomic.Bool
	queue       chan watchTouch
	cancel      context.CancelFunc
	nativeClose func()
	done        chan struct{}
	once        sync.Once
}

func (w *vaultWatch) stop() { w.once.Do(func() { w.cancel(); w.nativeClose(); <-w.done }) }
func requestRescan(ch chan watchTouch, overflow *atomic.Bool) {
	overflow.Store(true)
	select {
	case ch <- watchTouch{rescan: true}:
	default:
	}
}
func watchParts(path string) []string {
	out := []string{}
	if strings.HasPrefix(path, "/") {
		out = append(out, "/")
	}
	for i, s := range strings.Split(path, "/") {
		if s == "" {
			continue
		}
		if s == "." {
			if i == 0 && len(out) == 0 {
				out = append(out, s)
			}
			continue
		}
		out = append(out, s)
	}
	return out
}
func (e *Engine) indexableRel(root, abs string) string {
	if !utf8.ValidString(root) || !utf8.ValidString(abs) {
		return ""
	}
	r, p := watchParts(root), watchParts(abs)
	if len(p) <= len(r) {
		return ""
	}
	for i, s := range r {
		if p[i] != s {
			return ""
		}
	}
	for _, s := range p[len(r):] {
		if IsSkippedDir(s) {
			return ""
		}
	}
	set := e.policy()
	if !set.InProtectedDir(root) && (set.InProtectedDir(abs) || set.IsDeniedFile(abs)) {
		return ""
	}
	return strings.Join(p[len(r):], "/")
}
func (e *Engine) enqueueWatch(w *vaultWatch, root string, touch watchTouch, err error) {
	if err != nil {
		w.healthy.Store(false)
		touch = watchTouch{rescan: true}
	}
	if len(touch.paths) > watchMaxPaths {
		touch = watchTouch{rescan: true}
	}
	if !touch.rescan {
		paths := []string{}
		for _, p := range touch.paths {
			if e.indexableRel(root, p) != "" {
				paths = append(paths, p)
			}
		}
		if len(paths) == 0 {
			return
		}
		touch.paths = paths
	}
	select {
	case w.queue <- touch:
	default:
		requestRescan(w.queue, &w.overflow)
	}
}
func (e *Engine) ensureWatch(id int64) {
	e.mu.Lock()
	if e.closed || e.options.DisableWatch || e.watches[id] != nil || e.watchStarting[id] {
		e.mu.Unlock()
		return
	}
	if e.watchStarting == nil {
		e.watchStarting = map[int64]bool{}
	}
	e.watchStarting[id] = true
	e.tasks.Add(1)
	e.mu.Unlock()
	go func() {
		defer e.tasks.Done()
		v, err := e.store.GetVault(e.ctx, id)
		started := err == nil && e.startWatch(id, v.RootPath)
		if started && e.retiredWhileStarting(e.ctx, id) {
			e.stopWatch(id)
		}
		e.mu.Lock()
		delete(e.watchStarting, id)
		e.mu.Unlock()
		if !started {
			e.options.Logger.Debug("vault watcher unavailable; polling freshness", "vault", id)
		}
	}()
}
func (e *Engine) startWatch(id int64, root string) bool {
	if canonical, err := canonical(root); err == nil {
		root = canonical
	}
	ctx, cancel := context.WithCancel(e.ctx)
	w := &vaultWatch{queue: make(chan watchTouch, watchQueueSize), cancel: cancel, done: make(chan struct{})}
	w.healthy.Store(true)
	closeNative, err := startVaultNativeWatch(root, func(t watchTouch, err error) { e.enqueueWatch(w, root, t, err) })
	if err != nil {
		cancel()
		return false
	}
	w.nativeClose = closeNative
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		cancel()
		closeNative()
		return false
	}
	if e.watches == nil {
		e.watches = map[int64]*vaultWatch{}
	}
	e.watches[id] = w
	e.tasks.Add(1)
	e.mu.Unlock()
	go func() { defer e.tasks.Done(); defer close(w.done); e.watchLoop(ctx, id, root, w.queue, &w.overflow) }()
	return true
}
func (e *Engine) watchLoop(ctx context.Context, id int64, root string, ch <-chan watchTouch, overflow *atomic.Bool) {
	for {
		var first watchTouch
		select {
		case <-ctx.Done():
			return
		case item, ok := <-ch:
			if !ok {
				return
			}
			first = item
		}
		rescan := false
		paths := map[string]bool{}
		absorb := func(t watchTouch) {
			if rescan {
				return
			}
			if t.rescan {
				rescan = true
				clear(paths)
				return
			}
			for _, p := range t.paths {
				if rel := e.indexableRel(root, p); rel != "" {
					paths[rel] = true
					if len(paths) > watchMaxPaths {
						rescan = true
						clear(paths)
						break
					}
				}
			}
		}
		absorb(first)
		deadline := time.Now().Add(watchMaxBurst)
		closed := false
	burst:
		for {
			now := time.Now()
			if !now.Before(deadline) {
				break
			}
			end := now.Add(watchDebounce)
			if end.After(deadline) {
				end = deadline
			}
			timer := time.NewTimer(time.Until(end))
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case t, ok := <-ch:
				timer.Stop()
				if !ok {
					closed = true
					break burst
				}
				absorb(t)
			case <-timer.C:
				break burst
			}
		}
		dropped := overflow.Swap(false)
		rescan = rescan || dropped
		if rescan || len(paths) > 0 {
			if rescan || len(paths) > watchMaxPaths || e.touchedPathsDiffer(ctx, id, root, sortedSet(paths)) {
				e.KickScan(id)
			}
		}
		if closed {
			return
		}
	}
}
func (e *Engine) touchedPathsDiffer(ctx context.Context, id int64, root string, paths []string) bool {
	sigs, err := e.store.SigsFor(ctx, id, paths)
	if err != nil {
		return true
	}
	dirs := map[string]bool{}
	for _, rel := range paths {
		sig, indexed := sigs[rel]
		st, err := os.Lstat(joinPath(root, rel))
		switch {
		case err == nil && st.IsDir():
			dirs[rel] = true
		case err == nil && st.Mode().IsRegular():
			if !indexed || sig.Size != st.Size() || sig.MtimeNS != mtime(st) {
				return true
			}
		case err == nil:
			if indexed {
				return true
			}
		case indexed:
			return true
		default:
			dirs[rel] = false
		}
	}
	s := e.indexState(id)
	s.diskDirsMu.Lock()
	defer s.diskDirsMu.Unlock()
	for rel, present := range dirs {
		if s.diskDirs[rel] != present {
			return true
		}
	}
	return false
}
func (e *Engine) staleAfter(id int64) int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if w := e.watches[id]; w != nil && w.healthy.Load() {
		return watchedStaleSeconds
	}
	return 30
}
func (e *Engine) stopWatch(id int64) {
	e.mu.Lock()
	w := e.watches[id]
	delete(e.watches, id)
	e.mu.Unlock()
	if w != nil {
		w.stop()
	}
}
func (e *Engine) retiredWhileStarting(ctx context.Context, id int64) bool {
	_, err := e.store.GetVault(ctx, id)
	var ce core.Error
	return errors.As(err, &ce) && ce.Kind == core.NotFound
}
