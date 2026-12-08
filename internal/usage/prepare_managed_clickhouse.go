package usage

import (
	"context"
	"os"
	"otto/internal/usage/managedartifact"
	"path/filepath"
	"runtime"
)

// PrepareLatestClickHouse is an explicit host action, not boot discovery. It
// downloads/verifies a separate versioned candidate and never changes config,
// PATH, the running engine or existing ClickHouse analytics data. Activation is
// separately held until root compatibility/data-clone qualification completes.
func (e *Engine) PrepareLatestClickHouse(ctx context.Context) (managedartifact.Candidate, error) {
	return e.prepareManagedClickHouse(ctx, func(ctx context.Context, root string) (managedartifact.Candidate, error) {
		return managedartifact.Acquire(ctx, root, runtime.GOOS, runtime.GOARCH, nil)
	})
}
func (e *Engine) prepareManagedClickHouse(request context.Context, prepare func(context.Context, string) (managedartifact.Candidate, error)) (managedartifact.Candidate, error) {
	ctx, finish, err := e.beginAction(request)
	if err != nil {
		return managedartifact.Candidate{}, err
	}
	defer finish()
	root := filepath.Join(e.dir, "managed-artifacts")
	if err := os.Mkdir(root, 0700); err != nil && !os.IsExist(err) {
		return managedartifact.Candidate{}, err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return managedartifact.Candidate{}, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return managedartifact.Candidate{}, internal("managed artifact root must be private and nonsymlink", nil)
	}
	return prepare(ctx, root)
}
