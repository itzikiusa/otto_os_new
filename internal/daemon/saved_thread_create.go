package daemon

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
)

// SavedThreadStarter is an opt-in trusted host adapter. It must apply the
// provider launch policy (including configured defaults, canonical cwd and
// process confinement), check admit before both startup and the native create
// write, and return a connection only for the newly acknowledged conversation.
// An error without a connection means the adapter has reaped any attempt.
type SavedThreadStarter interface {
	Create(context.Context, SavedThreadCreateSpec, func() error) (SavedThreadConnection, error)
}

type SavedThreadCreateSpec struct {
	SavedThreadResume
	WorkspaceRoot      string
	AccessModeExplicit bool
}

func (e *savedThreadExecutor) createAction(starter SavedThreadStarter, checkCWD func(string, string) error,
	recheck func(*http.Request) (auth.Context, error)) func(*gin.Context, identity.User) {
	return func(c *gin.Context, user identity.User) {
		request := c.Request
		workspace := c.Param("id")
		// Workspace authorization precedes input disclosure and launcher entry.
		root, err := authorizedNewThreadWorkspace(request.Context(), e.store.Reader, user, workspace)
		if err != nil {
			writeSavedThreadsError(c, err)
			return
		}
		input, ok := decodeInstalledThreadCreate(c.Writer, request)
		if !ok {
			return
		}
		if !e.begin() {
			writeSavedThreadsError(c, continuationConflict("thread runtime is shutting down"))
			return
		}
		defer e.work.Done()
		ctx, cancel := e.ownedContext(request.Context())
		defer cancel()
		reauthorize := func(ctx context.Context) error {
			fresh, err := recheck(request.WithContext(ctx))
			if err == nil && (fresh.EffectiveUser.ID != user.ID || fresh.EffectiveUser.IsRoot != user.IsRoot) {
				return forbidden("thread actor changed")
			}
			return err
		}
		thread, err := e.createThread(ctx, starter, user, workspace, root, input, checkCWD, reauthorize)
		if err != nil {
			writeSavedThreadsError(c, sanitizeContinuationError(err))
			return
		}
		writeJSON(c.Writer, request, http.StatusCreated, thread)
	}
}

func authorizedNewThreadWorkspace(ctx context.Context, query interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, user identity.User, workspace string) (string, error) {
	var root, member *string
	err := query.QueryRowContext(ctx, `SELECT
		(SELECT root_path FROM workspaces WHERE id=?),
		(SELECT role FROM workspace_members WHERE workspace_id=? AND user_id=?)`,
		workspace, workspace, user.ID).Scan(&root, &member)
	if err != nil {
		return "", continuationStoreError()
	}
	role := savedThreadWorkspaceRole(user, workspace, member)
	if role != auth.Editor && role != auth.Admin {
		return "", forbidden("requires workspace editor")
	}
	if root == nil {
		return "", core.Error{Kind: core.NotFound, Detail: "workspace not found"}
	}
	return *root, nil
}

func (e *savedThreadExecutor) createThread(ctx context.Context, starter SavedThreadStarter, user identity.User, workspace, root string,
	input installedThreadCreateInput, checkCWD func(string, string) error, reauthorize func(context.Context) error) (savedClosedThread, error) {
	cwd := root
	if input.CWD != nil {
		cwd = *input.CWD
	}
	if !filepath.IsAbs(cwd) {
		return savedClosedThread{}, core.Error{Kind: core.Invalid, Detail: "thread working directory must be absolute"}
	}
	if err := checkCWD(root, cwd); err != nil {
		return savedClosedThread{}, err
	}
	spec := SavedThreadCreateSpec{
		SavedThreadResume: SavedThreadResume{
			ID: core.NewID(), Owner: user.ID, Workspace: workspace, Provider: input.Provider, CWD: cwd,
			AccessMode: "approval-required",
		},
		WorkspaceRoot: root, AccessModeExplicit: input.AccessMode != nil,
	}
	if input.Model != nil {
		spec.Model = *input.Model
	}
	if input.Effort != nil {
		spec.Effort = *input.Effort
	}
	title := "New thread"
	if input.Title != nil {
		title = *input.Title
	}
	generation := core.NewID()
	lock, ok := e.locks.TryLock(spec.ID)
	if !ok {
		return savedClosedThread{}, continuationConflict("thread identity is unavailable")
	}
	defer lock.Close()

	checkRoot := func(rootNow string, err error) error {
		if err == nil && rootNow != root {
			return continuationConflict("workspace directory changed")
		}
		return err
	}
	checkAdmission := func() error {
		// Let any earlier grant or workspace write commit, then read both
		// from the current profile before a provider admission decision.
		return e.store.WithWriteScope(ctx, func(ctx context.Context) error {
			if err := reauthorize(ctx); err != nil {
				return err
			}
			return checkRoot(authorizedNewThreadWorkspace(ctx, e.store.Reader, user, workspace))
		})
	}
	if err := checkAdmission(); err != nil {
		return savedClosedThread{}, err
	}
	var admitted, refused atomic.Bool
	admit := func() error {
		err := checkAdmission()
		if err == nil {
			err = checkCWD(root, cwd)
		}
		if err != nil {
			refused.Store(true)
			return err
		}
		admitted.Store(true)
		return nil
	}
	connection, err := starter.Create(ctx, spec, admit)
	kept := false
	if connection != nil {
		defer func() {
			if !kept {
				_ = connection.Close()
			}
		}()
	}
	if err != nil {
		return savedClosedThread{}, err
	}
	if connection == nil || !admitted.Load() || refused.Load() {
		return savedClosedThread{}, continuationConflict("provider create was not admitted")
	}
	if confirmed, ok := connection.(interface{ CreatedModel() string }); ok {
		model := confirmed.CreatedModel()
		if model == "" || (spec.Model != "" && model != spec.Model) {
			return savedClosedThread{}, continuationConflict("provider changed the installed Codex model")
		}
		spec.Model = model
		input.Model = &spec.Model
	}
	nativeID := connection.NativeThreadID()
	if strings.TrimSpace(nativeID) == "" || nativeID == spec.ID {
		return savedClosedThread{}, continuationConflict("provider did not acknowledge the new conversation")
	}
	if err := checkCWD(root, cwd); err != nil {
		return savedClosedThread{}, err
	}
	spec.NativeThreadID = nativeID

	var thread savedClosedThread
	var changes []events.AgentRuntimeEvent
	err = e.store.WithWriteScope(ctx, func(ctx context.Context) error {
		if err := reauthorize(ctx); err != nil {
			return err
		}
		return e.store.WithWrite(ctx, func(tx *sql.Tx) error {
			if err := checkRoot(authorizedNewThreadWorkspace(ctx, tx, user, workspace)); err != nil {
				return err
			}
			var duplicate bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_runtime_sessions WHERE provider=? AND native_thread_id=?)`,
				spec.Provider, nativeID).Scan(&duplicate); err != nil {
				return err
			}
			if duplicate {
				return continuationConflict("provider returned an existing conversation")
			}
			now := time.Now().UTC()
			stamp := now.Format(time.RFC3339Nano)
			_, err := tx.ExecContext(ctx, `INSERT INTO agent_runtime_sessions
			(id,workspace_id,provider,title,cwd,model,effort,native_thread_id,created_by,created_at,last_active_at,access_mode,title_auto)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, spec.ID, workspace, spec.Provider, title, cwd, input.Model, input.Effort,
				nativeID, user.ID, stamp, stamp, spec.AccessMode, input.TitleAuto)
			if err != nil {
				return err
			}
			if err := setThreadFence(ctx, tx, spec.ID, threadFence{generation, "ready"}); err != nil {
				return err
			}
			row, err := e.fence(ctx, tx, &user, spec.SavedThreadResume, threadFence{generation, "ready"})
			if err != nil {
				return err
			}
			identityChange := continuationEvent{
				eventType: "provider_thread.updated", kind: "provider_thread", entity: "thread", key: "provider_thread",
				body: map[string]any{"native_thread_id": nativeID, "context_usage": nil, "updated_at": stamp},
			}
			changes, err = e.saveEvents(ctx, tx, &row, now, identityChange, providerSessionEvent(spec.SavedThreadResume, "ready", stamp))
			thread = row.savedClosedThread
			thread.LastSequence = row.watermark
			return err
		})
	})
	if err != nil {
		return savedClosedThread{}, err
	}
	e.live.Store(spec.ID, &retainedProvider{SavedThreadResume: spec.SavedThreadResume, generation: generation, connection: connection})
	kept = true
	e.publish(changes)
	return thread, nil
}
