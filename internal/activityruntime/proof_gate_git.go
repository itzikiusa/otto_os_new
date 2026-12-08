package activityruntime

import (
	"context"
	"otto/internal/proof"
	"otto/internal/state"
	"reflect"
)

// ProofGateRepo is the minimal repository projection needed for session proof gating.
type ProofGateRepo struct {
	ID   string
	Path string
}

// ProofGateGitHost decouples ProofGate from otto/internal/gitservice.
type ProofGateGitHost interface {
	UsesStore(store *state.Store) bool
	ListWorkspaceRepos(ctx context.Context, workspaceID string) ([]ProofGateRepo, error)
	OpenRepoReader(ctx context.Context, cwd string) (proof.GitRepoReader, func())
}

func nilProofGateGitHost(h ProofGateGitHost) bool {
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

type neutralProofGateGitHost struct {
	store *state.Store
}

// NewNeutralProofGateGitHost preserves session proof gating (and non-Git checks)
// when built-in Git is disabled, returning no registered repos and nil Git reader.
func NewNeutralProofGateGitHost(store *state.Store) ProofGateGitHost {
	return neutralProofGateGitHost{store: store}
}

func (n neutralProofGateGitHost) UsesStore(store *state.Store) bool {
	return store != nil && n.store == store
}
func (neutralProofGateGitHost) ListWorkspaceRepos(context.Context, string) ([]ProofGateRepo, error) {
	return nil, nil
}
func (neutralProofGateGitHost) OpenRepoReader(context.Context, string) (proof.GitRepoReader, func()) {
	return nil, nil
}
