package githttp

import (
	"otto/internal/core"
	"otto/internal/gitread"
	"otto/internal/state"
)

type RequestGuard = gitread.RequestGuard

func NewPolicy(store *state.Store, guard RequestGuard) Policy {
	if store == nil || guard == nil {
		return nil
	}
	return gitread.NewPolicy(store, guard)
}

func forbidden(detail string) error { return core.Error{Kind: core.Forbidden, Detail: detail} }
