package skilleval

import (
	"context"
	"otto/internal/core"
	"otto/internal/state"
	"reflect"
)

// EvalGitHost decouples skill evaluation runtime from otto/internal/gitservice.
type EvalGitHost interface {
	UsesStore(store *state.Store) bool
	ResolveRepoForCWD(ctx context.Context, workspaceID, cwd string) (*string, error)
	DiffHeadCapped(ctx context.Context, path string, maxBytes int) (string, bool, error)
	WorkingDiffWithUntrackedCapped(ctx context.Context, path string, maxBytes int) (string, bool, error)
}

func nilEvalGitHost(h EvalGitHost) bool {
	if h == nil {
		return true
	}
	v := reflect.ValueOf(h)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	}
	return false
}

type neutralEvalGitHost struct {
	store *state.Store
}

// NewNeutralEvalGitHost allows skill eval runtime construction when built-in Git is disabled.
func NewNeutralEvalGitHost(store *state.Store) EvalGitHost {
	return neutralEvalGitHost{store: store}
}

func (n neutralEvalGitHost) UsesStore(store *state.Store) bool {
	return store != nil && n.store == store
}

func (neutralEvalGitHost) ResolveRepoForCWD(context.Context, string, string) (*string, error) {
	return nil, nil
}

func (neutralEvalGitHost) DiffHeadCapped(context.Context, string, int) (string, bool, error) {
	return "", false, core.Error{Kind: core.Conflict, Detail: "built-in git is disabled"}
}

func (neutralEvalGitHost) WorkingDiffWithUntrackedCapped(context.Context, string, int) (string, bool, error) {
	return "", false, core.Error{Kind: core.Conflict, Detail: "built-in git is disabled"}
}
