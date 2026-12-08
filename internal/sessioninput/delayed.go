package sessioninput

import (
	"context"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"time"
)

// DelayInput blocks until this owned delayed write is finished or canceled. The
// caller owns admission, the goroutine (if desired), and joining before Store
// and manager shutdown. It reauthenticates after the delay, never at scheduling.
func DelayInput(ctx context.Context, store *state.Store, manager *sessionmanager.Manager, user, id, bearer, text string, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if store == nil || manager == nil {
		return core.Error{Kind: core.Internal, Detail: "delayed session input requires actual store and manager"}
	}
	actor, e := auth.New(store).Authenticate(ctx, bearer)
	if e != nil {
		return e
	}
	if actor.EffectiveUser.ID != user || actor.MCPOnly || actor.Scope != nil {
		return core.Error{Kind: core.Unauthorized}
	}
	row, e := manager.Get(ctx, id)
	if e != nil {
		return e
	}
	if e = CheckUser(ctx, store, user, row); e != nil {
		return e
	}
	return manager.HumanInput(ctx, id, user, false, true, []byte(text+"\n"))
}
