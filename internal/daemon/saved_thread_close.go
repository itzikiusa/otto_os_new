package daemon

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/threadhistory"
)

func (e *savedThreadExecutor) closeAction(authorize func(*http.Request) (auth.Context, error)) func(*gin.Context, identity.User) {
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
		lock, ok := e.locks.TryLock(id)
		if !ok {
			writeSavedThreadsError(c, continuationConflict("saved thread is changing generation or settling a turn"))
			return
		}
		defer lock.Close()
		recheck := func(ctx context.Context) error {
			fresh, err := authorize(c.Request.WithContext(ctx))
			if err == nil && (fresh.EffectiveUser.ID != user.ID || fresh.EffectiveUser.IsRoot != user.IsRoot) {
				return forbidden("thread actor changed")
			}
			return err
		}
		err := e.closeSettledThread(ctx, user, id, recheck)
		// Once quiescing has begun, settle the authorized operation even when
		// the client leaves. Refresh authority before returning any row data.
		if err == nil {
			err = recheck(ctx)
		}
		var response any
		if err == nil {
			response, err = readSavedClosedThread(ctx, e.store, user, id, false, threadhistory.Options{})
		}
		if err != nil {
			writeSavedThreadsError(c, sanitizeContinuationError(err))
			return
		}
		writeJSON(c.Writer, c.Request, http.StatusOK, response)
	}
}

func (e *savedThreadExecutor) closeSettledThread(ctx context.Context, user identity.User, id string, recheck func(context.Context) error) error {
	var live *retainedProvider
	var changes []events.AgentRuntimeEvent
	err := e.store.WithWriteScope(ctx, func(ctx context.Context) error {
		if err := recheck(ctx); err != nil {
			return err
		}
		return e.store.WithWrite(ctx, func(tx *sql.Tx) error {
			row, err := continuationRowFor(ctx, tx, &user, id)
			if err != nil || row.closed {
				return err
			}
			spec, err := readRetainedRoute(row.savedClosedThread)
			if err != nil {
				return err
			}
			if row.fence.Generation == "" {
				return continuationConflict("thread has no owned generation to close")
			}
			if err := checkSavedQueueEmpty(ctx, tx, id); err != nil {
				return err
			}
			if row.watermark > 1<<53-3 {
				return continuationConflict("saved thread sequence limit reached")
			}

			value, ownsConnection := e.live.Load(id)
			if !ownsConnection {
				if row.fence.Phase != "dormant" {
					return continuationConflict("another or unconfirmed generation owns this thread")
				}
				changes, err = e.commitClosedThread(ctx, tx, &row, spec)
				return err
			}
			live = value.(*retainedProvider)
			if live.SavedThreadResume != spec || live.generation != row.fence.Generation {
				return continuationConflict("thread generation changed")
			}
			if row.fence.Phase == "closing" && live.closeRequested {
				return nil
			}
			if row.fence.Phase != "ready" {
				return continuationConflict("thread is busy or its generation changed")
			}
			return setThreadFence(ctx, tx, id, threadFence{live.generation, "closing"})
		})
	})
	if err != nil {
		return err
	}
	if live != nil {
		live.closeRequested = true
		return e.finishOwnedClose(live)
	}
	e.publish(changes)
	return nil
}

// Retry under the same generation if either transport close or persistence
// failed. A successful transport close is remembered until the final commit.
func (e *savedThreadExecutor) finishOwnedClose(live *retainedProvider) error {
	if !live.stopped {
		if err := live.connection.Close(); err != nil {
			return continuationConflict("could not confirm the provider connection stopped")
		}
		live.stopped = true
	}
	saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var changes []events.AgentRuntimeEvent
	err := e.store.WithWrite(saveCtx, func(tx *sql.Tx) error {
		row, err := e.fence(saveCtx, tx, nil, live.SavedThreadResume, threadFence{live.generation, "closing"})
		if err != nil {
			return err
		}
		changes, err = e.commitClosedThread(saveCtx, tx, &row, live.SavedThreadResume)
		return err
	})
	if err == nil {
		e.live.CompareAndDelete(live.ID, live)
		e.publish(changes)
	}
	return err
}

func (e *savedThreadExecutor) commitClosedThread(ctx context.Context, tx *sql.Tx, row *continuationRow,
	spec SavedThreadResume) ([]events.AgentRuntimeEvent, error) {
	if _, err := tx.ExecContext(ctx, `UPDATE agent_runtime_sessions SET closed=1 WHERE id=?`, spec.ID); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	changes, err := e.saveEvents(ctx, tx, row, now, providerSessionEvent(spec, "stopped", now.Format(time.RFC3339Nano)),
		continuationEvent{eventType: "session.closed"})
	if err != nil {
		return nil, err
	}
	return changes, setThreadFence(ctx, tx, spec.ID, threadFence{row.fence.Generation, "dormant"})
}
