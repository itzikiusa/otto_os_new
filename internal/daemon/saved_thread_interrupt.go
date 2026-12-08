package daemon

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"sync/atomic"

	"github.com/gin-gonic/gin"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/threadhistory"
)

var errSavedThreadTurnInterrupted = fmt.Errorf("provider confirmed interruption: %w", context.Canceled)

// An interruptible connection owns the native identity of its acknowledged
// turn and calls admit at the actual provider write. Terminal settlement still
// comes from the result returned by Start.
type savedThreadInterruptible interface {
	Interrupt(context.Context, func() error) (bool, error)
}

type savedThreadInterruptResponse struct {
	Interrupted     bool `json:"interrupted"`
	BackgroundTasks int  `json:"background_tasks"`
}

func (e *savedThreadExecutor) interruptAction(authorize func(*http.Request) (auth.Context, error)) func(*gin.Context, identity.User) {
	return func(c *gin.Context, user identity.User) {
		id, ok := savedThreadPathID(c)
		if !ok {
			return
		}
		if !e.begin() {
			writeSavedThreadsError(c, continuationConflict("thread runtime is shutting down"))
			return
		}
		defer e.work.Done()
		ctx, cancel := e.ownedContext(c.Request.Context())
		defer cancel()
		if _, err := readSavedClosedThread(ctx, e.store, user, id, false, threadhistory.Options{}); err != nil {
			writeSavedThreadsError(c, err)
			return
		}
		recheck := func(ctx context.Context) error {
			current, err := authorize(c.Request.WithContext(ctx))
			if err == nil && (current.EffectiveUser.ID != user.ID || current.EffectiveUser.IsRoot != user.IsRoot) {
				return forbidden("thread actor changed")
			}
			return err
		}

		interrupted, err := e.interruptOwnedTurn(ctx, user, id, recheck)
		if err != nil {
			writeSavedThreadsError(c, sanitizeContinuationError(err))
			return
		}
		writeJSON(c.Writer, c.Request, http.StatusOK, savedThreadInterruptResponse{Interrupted: interrupted})
	}
}

func (e *savedThreadExecutor) interruptOwnedTurn(ctx context.Context, user identity.User, id string,
	reauthorize func(context.Context) error) (bool, error) {
	// Resolve the current credential while owning write admission, before
	// opening the transaction. The credential lookup can touch its session.
	withAuthority := func(write func(context.Context, *sql.Tx) error) error {
		return e.store.WithWriteScope(ctx, func(ctx context.Context) error {
			if err := reauthorize(ctx); err != nil {
				return err
			}
			return e.store.WithWrite(ctx, func(tx *sql.Tx) error { return write(ctx, tx) })
		})
	}
	var live *retainedProvider
	var watermark int64
	err := withAuthority(func(ctx context.Context, tx *sql.Tx) error {
		row, err := continuationRowFor(ctx, tx, &user, id)
		if err != nil || row.fence.Phase != "working" {
			return err
		}
		value, ok := e.live.Load(id)
		if !ok {
			return continuationConflict("saved thread turn is owned by another generation")
		}
		owned := value.(*retainedProvider)
		pin, err := readRetainedRoute(row.savedClosedThread)
		if err != nil {
			return err
		}
		if owned.generation != row.fence.Generation || owned.SavedThreadResume != pin {
			return continuationConflict("saved thread turn changed generation")
		}
		live = owned
		watermark = row.watermark
		return nil
	})
	if err != nil || live == nil {
		return false, err
	}
	interrupt, ok := live.connection.(savedThreadInterruptible)
	if !ok {
		return false, continuationConflict("this owned provider cannot interrupt a turn")
	}
	fence := threadFence{live.generation, "working"}
	var attempted, admitted atomic.Bool
	// No per-Thread lock is held while the RPC waits. The matching terminal
	// can arrive first and must be allowed to settle the working generation.
	didInterrupt, err := interrupt.Interrupt(ctx, func() error {
		if attempted.Swap(true) {
			return continuationConflict("duplicate interrupt admission")
		}
		err := withAuthority(func(ctx context.Context, tx *sql.Tx) error {
			row, err := e.fence(ctx, tx, &user, live.SavedThreadResume, fence)
			if err != nil {
				return err
			}
			current, ok := e.live.Load(id)
			if !ok || current != live || row.watermark != watermark {
				return continuationConflict("saved thread turn changed before interrupt admission")
			}
			return nil
		})
		admitted.Store(err == nil)
		return err
	})
	if err == nil && didInterrupt && !admitted.Load() {
		err = continuationConflict("provider did not acknowledge an admitted interrupt")
	}
	return didInterrupt, err
}
