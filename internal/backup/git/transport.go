//go:build !otto_git_plugin_only

package backupgit

import (
	"context"
	"errors"
	"otto/internal/backup/archive"
	"otto/internal/gitservice"
	"reflect"
	"sync"
)

type Transport struct {
	host     Host
	options  gitservice.Options
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	admitted sync.WaitGroup
	once     sync.Once
}

// Host exposes borrowed-owner identity for composition validation only.
func (t *Transport) Host() Host { return t.host }

func nilHost(host Host) bool {
	if host == nil {
		return true
	}
	v := reflect.ValueOf(host)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}
func New(host Host, options gitservice.Options) (*Transport, error) {
	if nilHost(host) || options.Lifecycle == nil {
		return nil, errors.New("Git snapshot transport requires the actual archive host and lifecycle")
	}
	if e := options.Lifecycle.Err(); e != nil {
		return nil, context.Cause(options.Lifecycle)
	}
	ctx, cancel := context.WithCancel(options.Lifecycle)
	options.Lifecycle = ctx
	options.Environment = append([]string(nil), options.Environment...)
	return &Transport{host: host, options: options, ctx: ctx, cancel: cancel}, nil
}
func (t *Transport) begin(request context.Context) (context.Context, func(), error) {
	if request == nil {
		return nil, nil, invalid("Git snapshot request requires a context")
	}
	if e := request.Err(); e != nil {
		return nil, nil, context.Cause(request)
	}
	t.mu.Lock()
	if t.closed || t.ctx.Err() != nil {
		t.mu.Unlock()
		return nil, nil, conflict("Git snapshot transport is shutting down")
	}
	t.admitted.Add(1)
	t.mu.Unlock()
	ctx, cancel := context.WithCancelCause(request)
	stop := context.AfterFunc(t.ctx, func() { cancel(context.Cause(t.ctx)) })
	var once sync.Once
	done := func() { once.Do(func() { stop(); cancel(context.Canceled); t.admitted.Done() }) }
	return ctx, done, nil
}
func (t *Transport) Close() error {
	if t == nil {
		return nil
	}
	t.once.Do(func() { t.mu.Lock(); t.closed = true; t.cancel(); t.mu.Unlock(); t.admitted.Wait() })
	return nil
}

// run owns the canonical-repo lock through build/publication/restore. Mutations
// detach only after canonicalization and lock acquisition, like the source
// handler's owned guard transferred into tokio::spawn. Close still cancels/joins.
func run[T any](t *Transport, request context.Context, path, action string, detail any, lock bool, body func(context.Context, *Repository) (T, error)) (T, error) {
	var zero T
	ctx, done, e := t.begin(request)
	if e != nil {
		return zero, e
	}
	defer done()
	repo, e := OpenRepository(ctx, path, t.options)
	if e != nil {
		return zero, e
	}
	return runCanonical(t, ctx, repo, action, detail, lock, body)
}

func runCanonical[T any](t *Transport, ctx context.Context, repo *Repository, action string, detail any, lock bool, body func(context.Context, *Repository) (T, error)) (T, error) {
	var zero T
	audit, _ := ctx.Value(mutationAuditKey{}).(MutationAudit)
	if lock {
		release, e := lockRepository(ctx, repo.path)
		if e != nil {
			return zero, e
		}
		defer release()
	}
	if e := ctx.Err(); e != nil {
		return zero, context.Cause(ctx)
	}
	if action != "" {
		ctx = t.ctx
	}
	result, err := body(ctx, repo)
	if err == nil && action != "" && audit != nil {
		audit(ctx, action, repo.path, detail)
	}
	return result, err
}
func (t *Transport) RepoStatus(ctx context.Context, req RepoRequest) (GitStatus, error) {
	return run(t, ctx, req.RepoPath, "", nil, false, func(ctx context.Context, r *Repository) (GitStatus, error) { return r.Status(ctx) })
}
func (t *Transport) build(ctx context.Context) (*Snapshot, error) {
	a, e := t.host.BuildSnapshot(ctx, archive.SnapshotOptions{Portable: true, IncludeFiles: true})
	if e != nil {
		return nil, e
	}
	return SnapshotFromArchive(a.Value())
}
func (t *Transport) Preview(ctx context.Context, req RepoRequest) (*ExportPreview, error) {
	return run(t, ctx, req.RepoPath, "", nil, true, func(ctx context.Context, r *Repository) (*ExportPreview, error) {
		s, e := t.build(ctx)
		if e != nil {
			return nil, e
		}
		return r.preview(ctx, s)
	})
}
func (t *Transport) Export(ctx context.Context, req ExportRequest) (*ExportPreview, error) {
	return run(t, ctx, req.RepoPath, "state.git.export", nil, true, func(ctx context.Context, r *Repository) (*ExportPreview, error) {
		s, e := t.build(ctx)
		if e != nil {
			return nil, e
		}
		return r.export(ctx, s, req.PreviewToken)
	})
}
func (t *Transport) Commit(ctx context.Context, req CommitRequest) (StatusResult, error) {
	return run(t, ctx, req.RepoPath, "state.git.commit", nil, true, func(ctx context.Context, r *Repository) (StatusResult, error) {
		s, e := r.commit(ctx, req.ExpectedHead, req.Message, req.SnapshotDigest)
		return StatusResult{s}, e
	})
}
func (t *Transport) Sync(ctx context.Context, req SyncRequest) (StatusResult, error) {
	return run(t, ctx, req.RepoPath, "state.git.sync", map[string]any{"action": req.Action}, true, func(ctx context.Context, r *Repository) (StatusResult, error) {
		s, e := r.sync(ctx, req.ExpectedHead, req.Action, req.Remote)
		return StatusResult{s}, e
	})
}
func readArchive(r *Repository) (archive.StateArchive, error) {
	v, e := ReadSnapshot(r.path)
	if e != nil {
		return archive.StateArchive{}, e
	}
	a, e := archive.ParseArchiveValue(v)
	if e != nil {
		return archive.StateArchive{}, invalid("Invalid snapshot archive")
	}
	return a, nil
}
func (t *Transport) RestorePreview(ctx context.Context, req RestoreRequest) (archive.RestorePreview, error) {
	return run(t, ctx, req.RepoPath, "", nil, true, func(ctx context.Context, r *Repository) (archive.RestorePreview, error) {
		a, e := readArchive(r)
		if e != nil {
			return archive.RestorePreview{}, e
		}
		return t.host.PreviewRestore(ctx, a, req.Conflicts)
	})
}
func (t *Transport) Restore(ctx context.Context, req RestoreRequest) (archive.RestoreResult, error) {
	return run(t, ctx, req.RepoPath, "state.git.restore", nil, true, func(ctx context.Context, r *Repository) (archive.RestoreResult, error) {
		a, e := readArchive(r)
		if e != nil {
			return archive.RestoreResult{}, e
		}
		return t.host.RestoreSnapshot(ctx, a, archive.RestoreOptions{Conflicts: req.Conflicts, PreviewToken: req.PreviewToken, Confirm: req.Confirm})
	})
}
