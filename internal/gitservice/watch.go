package gitservice

import (
	"context"
	"errors"
	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var ErrWatchUnavailable = errors.New("recursive OS filesystem watching is unavailable in this build")

type WatchBatch struct {
	Paths  []string
	Rescan bool
}
type WatchChange struct {
	RepoID, WorkspaceID string
	Paths               *[]string
}
type WatchStream interface{ Close() error }
type WatchOptions struct {
	Open       func([]string, func(WatchBatch)) (WatchStream, error)
	Emit       func(WatchChange)
	LastStatus func(string) time.Duration
}

func WatchEventGap(last time.Duration) time.Duration {
	return min(5*time.Second, max(400*time.Millisecond, last*2))
}

type watchTouched struct {
	paths []string
	any   bool
}

func (t *watchTouched) note(root, gitdir, path string) {
	if rel, ok := watchRelative(gitdir, path); ok {
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) > 1 && parts[0] == "refs" && (parts[1] == "remotes" || parts[1] == "tags") {
			return
		}
		t.any = true
		return
	}
	rel, ok := watchRelative(root, path)
	if !ok || rel == "" {
		t.any = true
		return
	}
	if t.any {
		return
	}
	rel = filepath.ToSlash(rel)
	for _, old := range t.paths {
		if old == rel {
			return
		}
	}
	if len(t.paths) >= 64 {
		t.any = true
		t.paths = nil
	} else {
		t.paths = append(t.paths, rel)
	}
}
func watchRelative(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, filepath.Clean(path))
	if rel == "." {
		rel = ""
	}
	return rel, err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

type watchFilter struct {
	root, gitdir string
	matcher      gitignore.Matcher
}

func newWatchFilter(root, gitdir string) watchFilter {
	patterns := []gitignore.Pattern{}
	add := func(path string, domain []string) {
		data, err := os.ReadFile(path)
		if err != nil {
			return
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSuffix(line, "\r")
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			patterns = append(patterns, gitignore.ParsePattern(line, domain))
		}
	}
	add(filepath.Join(root, ".gitignore"), nil)
	add(filepath.Join(gitdir, "info", "exclude"), nil)
	directory, err := os.Open(root)
	if err == nil {
		defer directory.Close()
		entries, _ := directory.ReadDir(512)
		for _, entry := range entries {
			if entry.Name() == ".git" || !entry.IsDir() {
				continue
			}
			add(filepath.Join(root, entry.Name(), ".gitignore"), []string{entry.Name()})
		}
	}
	return watchFilter{root, gitdir, gitignore.NewMatcher(patterns)}
}
func (f watchFilter) relevant(path string) bool {
	if rel, ok := watchRelative(f.gitdir, path); ok {
		first := strings.Split(filepath.ToSlash(rel), "/")[0]
		switch first {
		case ".", "", "index", "HEAD", "packed-refs", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "REBASE_HEAD", "refs", "rebase-merge", "rebase-apply":
			return true
		}
		return false
	}
	rel, ok := watchRelative(f.root, path)
	if !ok {
		return false
	}
	if rel == "." || rel == "" {
		return true
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for _, part := range parts {
		if part == ".git" || part == "node_modules" {
			return false
		}
	}
	info, _ := os.Stat(path)
	isDir := info != nil && info.IsDir()
	if f.matcher.Match(parts, isDir) {
		return false
	}
	for i := 1; i < len(parts); i++ {
		if f.matcher.Match(parts[:i], true) {
			return false
		}
	}
	return true
}

type watchEntry struct {
	mu                            sync.Mutex
	repo, workspace, root, gitdir string
	filter                        watchFilter
	touched                       watchTouched
	pending, closed               bool
	lastEmit                      time.Time
	lastTouch                     time.Time
	ctx                           context.Context
	cancel                        context.CancelFunc
	wake                          chan struct{}
	stream                        WatchStream
	done                          chan struct{}
	options                       WatchOptions
}

func (e *watchEntry) receive(batch WatchBatch) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.ctx.Err() != nil {
		return
	}
	hit := batch.Rescan
	for _, path := range batch.Paths {
		path = filepath.Clean(path)
		if filepath.Base(path) == ".gitignore" {
			e.filter = newWatchFilter(e.root, e.gitdir)
		}
		if e.filter.relevant(path) {
			hit = true
			e.touched.note(e.root, e.gitdir, path)
		}
	}
	if batch.Rescan {
		e.touched.any = true
	}
	if hit && !e.pending {
		e.pending = true
		select {
		case e.wake <- struct{}{}:
		default:
		}
	}
}
func (e *watchEntry) dispatch() {
	defer close(e.done)
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-e.wake:
			e.mu.Lock()
			last := time.Duration(0)
			if e.options.LastStatus != nil {
				last = e.options.LastStatus(e.repo)
			}
			gap := WatchEventGap(last)
			wait := 150 * time.Millisecond
			if !e.lastEmit.IsZero() {
				wait = max(wait, gap-time.Since(e.lastEmit))
			}
			e.mu.Unlock()
			timer := time.NewTimer(wait)
			select {
			case <-e.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			e.mu.Lock()
			if e.closed || e.ctx.Err() != nil {
				e.mu.Unlock()
				return
			}
			touched := e.touched
			e.touched = watchTouched{}
			e.pending = false
			e.lastEmit = time.Now()
			e.mu.Unlock()
			var paths *[]string
			if !touched.any {
				values := append([]string{}, touched.paths...)
				paths = &values
			}
			if e.options.Emit != nil {
				e.options.Emit(WatchChange{e.repo, e.workspace, paths})
			}
		}
	}
}
func (e *watchEntry) close() {
	e.mu.Lock()
	e.closed = true
	e.cancel()
	stream := e.stream
	e.mu.Unlock()
	if stream != nil {
		_ = stream.Close()
	}
	<-e.done
}

type RepoWatchers struct {
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	entries map[string]*watchEntry
	options WatchOptions
	closed  bool
}

func NewRepoWatchers(parent context.Context, options WatchOptions) *RepoWatchers {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	if options.Open == nil {
		options.Open = OpenNativeWatch
	}
	return &RepoWatchers{ctx: ctx, cancel: cancel, options: options, entries: map[string]*watchEntry{}}
}
func (w *RepoWatchers) Touch(repo, workspace, root, gitdir string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return context.Canceled
	}
	now := time.Now()
	for id, entry := range w.entries {
		if now.Sub(entry.lastTouch) >= 15*time.Minute {
			delete(w.entries, id)
			entry.close()
		}
	}
	if entry := w.entries[repo]; entry != nil {
		entry.lastTouch = now
		return nil
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	root, err = filepath.Abs(canonical)
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(gitdir); err == nil {
		gitdir = real
	} else {
		gitdir = filepath.Join(root, ".git")
	}
	ctx, cancel := context.WithCancel(w.ctx)
	entry := &watchEntry{repo: repo, workspace: workspace, root: root, gitdir: gitdir, filter: newWatchFilter(root, gitdir), lastTouch: now, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1), done: make(chan struct{}), options: w.options}
	go entry.dispatch()
	paths := []string{root}
	if _, inside := watchRelative(root, gitdir); !inside {
		paths = append(paths, gitdir)
	}
	stream, err := w.options.Open(paths, entry.receive)
	if err != nil {
		entry.close()
		return err
	}
	entry.stream = stream
	if len(w.entries) >= 32 {
		oldest := ""
		var at time.Time
		for id, item := range w.entries {
			if oldest == "" || item.lastTouch.Before(at) {
				oldest = id
				at = item.lastTouch
			}
		}
		old := w.entries[oldest]
		delete(w.entries, oldest)
		old.close()
	}
	w.entries[repo] = entry
	return nil
}
func (w *RepoWatchers) Forget(repo string) {
	w.mu.Lock()
	entry := w.entries[repo]
	delete(w.entries, repo)
	w.mu.Unlock()
	if entry != nil {
		entry.close()
	}
}
func (w *RepoWatchers) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	w.cancel()
	entries := w.entries
	w.entries = map[string]*watchEntry{}
	w.mu.Unlock()
	for _, entry := range entries {
		entry.close()
	}
}
func (g *LocalGit) GitDirectory() string { return g.gitDir() }
