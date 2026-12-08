package skillevalscore

import (
	"context"
	"otto/internal/proof"
	"otto/internal/state"
	"reflect"
)

// GitHost decouples skill evaluation scoring from otto/internal/gitservice.
type GitHost interface {
	UsesStore(store *state.Store) bool
	ResolveRepoForCWD(ctx context.Context, workspaceID, cwd string) (*string, error)
	OpenRepoReader(ctx context.Context, cwd string) (proof.GitRepoReader, func())
}

func nilGitHost(h GitHost) bool {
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

type neutralGitHost struct {
	store *state.Store
}

// NewNeutralGitHost allows skill scoring construction when built-in Git is disabled.
func NewNeutralGitHost(store *state.Store) GitHost { return neutralGitHost{store: store} }

func (n neutralGitHost) UsesStore(store *state.Store) bool { return store != nil && n.store == store }
func (neutralGitHost) ResolveRepoForCWD(context.Context, string, string) (*string, error) {
	return nil, nil
}
func (neutralGitHost) OpenRepoReader(context.Context, string) (proof.GitRepoReader, func()) {
	return nil, nil
}
