package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/keyedlocks"
	"otto/internal/mcp/caller"
	"otto/internal/state"
	"otto/internal/threadhistory"

	"github.com/gin-gonic/gin"
)

const savedClosedThreadsPath = "/api/v1/runtime-sessions"

type savedThreadMountOptions struct {
	continuation  *savedThreadExecutor
	starter       SavedThreadStarter
	checkFreshCWD func(workspaceRoot, cwd string) error
	timeline      threadhistory.TimelinePlanner
	queueBus      *events.Bus
}

func mountSavedClosedThreads(router *gin.Engine, store *state.Store, tokens *auth.Repo, grants *access.GrantsRepo, options ...savedThreadMountOptions) bool {
	existingRelease := store.IsExistingRelease()
	structuredStorage, storageErr := store.HasStructuredThreadStorage(context.Background())
	var opts savedThreadMountOptions
	if len(options) == 1 {
		opts = options[0]
	}
	freshCreate := opts.starter != nil && opts.continuation != nil && opts.checkFreshCWD != nil
	hasLifecycle := opts.continuation != nil && (existingRelease || freshCreate)
	var lifecycle savedThreadLifecycleActions
	if !hasLifecycle {
		disabled := false
		lifecycle.Close = &disabled
		lifecycle.Reopen = &disabled
	}
	authorizeCredential := savedThreadAuthorization(memoryHTTPResolve(tokens), grants)
	authorized := func(r *http.Request) (identity.User, error) {
		credential, err := authorizeCredential(r)
		return credential.EffectiveUser, err
	}
	protectedBy := func(authority func(*http.Request) (auth.Context, error), serve func(*gin.Context, identity.User)) gin.HandlerFunc {
		return func(c *gin.Context) {
			credential, err := authority(c.Request)
			if err != nil {
				writeSavedThreadsError(c, err)
				return
			}
			serve(c, credential.EffectiveUser)
		}
	}
	protected := func(serve func(*gin.Context, identity.User)) gin.HandlerFunc {
		return protectedBy(authorizeCredential, serve)
	}
	list := protected(func(c *gin.Context, user identity.User) {
		if storageErr != nil {
			writeSavedThreadsError(c, savedThreadReadError())
			return
		}
		if !structuredStorage {
			writeJSON(c.Writer, c.Request, http.StatusOK, []savedClosedThread{})
			return
		}
		threads, err := listSavedClosedThreads(c.Request.Context(), store, user)
		if err != nil {
			writeSavedThreadsError(c, core.Error{Kind: core.Internal, Detail: "list saved closed threads"})
			return
		}
		writeSavedThreadList(c, threads, lifecycle)
	})
	readWorkspace := savedWorkspaceThreadsHandler(store, structuredStorage, lifecycle)
	workspaceList := protected(func(c *gin.Context, user identity.User) {
		if storageErr != nil {
			writeSavedThreadsError(c, savedThreadReadError())
			return
		}
		readWorkspace(c, user)
	})
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		router.Handle(method, savedClosedThreadsPath, list)
		router.Handle(method, "/api/v1/workspaces/:id/runtime-sessions", workspaceList)
	}
	if !structuredStorage {
		return false
	}
	detail := protected(savedClosedThreadHandler(store, false, nil, authorized, lifecycle))
	history := protected(savedClosedThreadHandler(store, true, opts.timeline, authorized, lifecycle))
	item := protected(savedClosedItemHandler(store))
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		router.Handle(method, savedClosedThreadsPath+"/:id", detail)
		router.Handle(method, savedClosedThreadsPath+"/:id/events", history)
		router.Handle(method, savedClosedThreadsPath+"/:id/items/:item_id", item)
	}
	mountDrafts := func(query string, storageErr error) {
		draftPath := savedClosedThreadsPath + "/:id/draft"
		draftPerson := savedDraftPersonAuthorization(authorizeCredential)
		draftWrite := savedDraftPersonAuthorization(currentSavedThreadWriteAuthorization(store))
		read := savedClosedDraftHandler(store, query)
		write := saveClosedDraftHandler(store, query, draftWrite)
		if storageErr != nil {
			read = func(c *gin.Context, _ identity.User) {
				writeSavedThreadsError(c, savedThreadReadError())
			}
			write = read
		}
		router.GET(draftPath, protectedBy(draftPerson, read))
		router.PUT(draftPath, protectedBy(draftPerson, write))
	}
	createMounted := false
	if existingRelease {
		peers := savedThreadPeersHandler(store, authorizeCredential)
		attachment := protected(savedClosedAttachmentHandler(store))
		toolImage := protected(savedClosedToolImageHandler(store))
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			router.Handle(method, savedClosedThreadsPath+"/:id/peers", peers)
			router.Handle(method, savedClosedThreadsPath+"/:id/attachments/:attachment_id", attachment)
			router.Handle(method, savedClosedThreadsPath+"/:id/items/:item_id/images/:index", toolImage)
		}
		queueLocks := &keyedlocks.Locks[string]{}
		if opts.continuation != nil {
			queueLocks = &opts.continuation.locks
		}
		router.DELETE(savedClosedThreadsPath+"/:id/queue/:queued_id",
			protected(savedClosedUnqueueHandler(store, queueLocks, opts.queueBus, currentSavedThreadWriteAuthorization(store))))
		mountDrafts(savedDraftThreadByID, nil)
		router.PATCH(savedClosedThreadsPath+"/:id", protected(savedClosedThreadEditHandler(store, nil, lifecycle)))
	} else if freshCreate {
		router.POST("/api/v1/workspaces/:id/runtime-sessions",
			protected(opts.continuation.createAction(opts.starter, opts.checkFreshCWD, currentSavedThreadWriteAuthorization(store))))
		createMounted = true
		router.PATCH(savedClosedThreadsPath+"/:id", protected(savedClosedThreadEditHandler(store, currentSavedThreadWriteAuthorization(store), lifecycle)))
		draftStorage, draftStorageErr := store.HasStructuredThreadDraftStorage(context.Background())
		if draftStorage || draftStorageErr != nil {
			mountDrafts(freshOwnedDraftThreadByID, draftStorageErr)
		}
	} else {
		return false
	}
	if hasLifecycle {
		router.POST(savedClosedThreadsPath+"/:id/close", protected(opts.continuation.closeAction(currentSavedThreadWriteAuthorization(store))))
		router.POST(savedClosedThreadsPath+"/:id/interrupt", protected(opts.continuation.interruptAction(currentSavedThreadWriteAuthorization(store))))
		router.POST(savedClosedThreadsPath+"/:id/reopen", protected(opts.continuation.action(true, currentSavedThreadWriteAuthorization(store))))
		router.POST(savedClosedThreadsPath+"/:id/prompt", protected(opts.continuation.action(false, currentSavedThreadWriteAuthorization(store))))
	}
	return createMounted
}

// Draft writes check the current durable credential and grant under the
// writer, after earlier permission changes have committed.
func currentSavedThreadWriteAuthorization(store *state.Store) func(*http.Request) (auth.Context, error) {
	return savedThreadAuthorization(awsFullAuthContext(auth.New(store)), access.NewGrantsRepo(store))
}

func savedThreadAuthorization(resolve func(*http.Request) (auth.Context, error), grants *access.GrantsRepo) func(*http.Request) (auth.Context, error) {
	return func(r *http.Request) (auth.Context, error) {
		a, err := resolve(r)
		if err != nil {
			return a, err
		}
		switch {
		case a.MCPOnly:
			err = forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted")
		case a.Scope != nil && a.Scope.OTPPending:
			err = forbidden("share requires email-OTP verification")
		case a.Scope != nil:
			err = forbidden("share token is scoped to a single session")
		default:
			need := access.View
			if r.Method != http.MethodGet {
				need = access.Edit
			}
			err = grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Agents, need, "requires agents:"+need.String())
		}
		if err == nil && (r.Method == http.MethodPatch || r.Method == http.MethodPost || r.Method == http.MethodDelete) && !caller.IsHuman(a) {
			err = forbidden("a person signed in to Otto must do this — an agent session's, MCP or share credential cannot")
		}
		return a, err
	}
}

func writeSavedThreadsError(c *gin.Context, err error) {
	status, problem := core.AsProblem(err)
	writeJSON(c.Writer, c.Request, status, problem)
}

type savedThreadLifecycleActions struct {
	Delete        bool  `json:"delete"`
	Close         *bool `json:"close,omitempty"`
	Reopen        *bool `json:"reopen,omitempty"`
	QueueDelivery bool  `json:"queue_delivery"`
}

func writeSavedThreadList(c *gin.Context, rows []savedClosedThread, lifecycle savedThreadLifecycleActions) {
	for i := range rows {
		rows[i].LifecycleActions = lifecycle
	}
	writeJSON(c.Writer, c.Request, http.StatusOK, rows)
}

type savedClosedThread struct {
	ID               string                      `json:"id"`
	WorkspaceID      string                      `json:"workspace_id"`
	Provider         string                      `json:"provider"`
	Title            string                      `json:"title"`
	CWD              string                      `json:"cwd"`
	Model            *string                     `json:"model,omitempty"`
	Effort           *string                     `json:"effort,omitempty"`
	NativeThreadID   *string                     `json:"native_thread_id,omitempty"`
	Status           string                      `json:"status"`
	AccessMode       string                      `json:"access_mode"`
	CreatedBy        string                      `json:"created_by"`
	CreatedAt        chronotime.Time             `json:"created_at"`
	LastActiveAt     chronotime.Time             `json:"last_active_at"`
	LastSequence     int64                       `json:"last_sequence"`
	ParentID         *string                     `json:"parent_id,omitempty"`
	UIControl        json.RawMessage             `json:"ui_control,omitempty"`
	Meta             json.RawMessage             `json:"meta,omitempty"`
	Capabilities     savedThreadCapabilities     `json:"capabilities"`
	LifecycleActions savedThreadLifecycleActions `json:"lifecycle_actions"`
	TitleAuto        bool                        `json:"title_auto,omitempty"`
	LastTurnStatus   *string                     `json:"last_turn_status,omitempty"`
	LastErrorClass   *string                     `json:"last_error_class,omitempty"`
	latestOwnedTurn  []byte
}

const savedThreadColumns = `id, workspace_id, provider, title, cwd, model,
	effort, native_thread_id, access_mode, created_by, created_at, last_active_at,
	last_seq, parent_id, ui_control, meta, title_auto, last_turn_status, last_error_class,
	CASE WHEN EXISTS (SELECT 1 FROM agent_runtime_entities WHERE session_id=runtime.id
		AND kind='` + continuationControlKind + `' AND entity_id='control') THEN
		(SELECT payload_json FROM agent_runtime_entities WHERE session_id=runtime.id AND kind='turn'
		 ORDER BY sequence DESC, entity_id LIMIT 1)
	END`

// Marker kinds live in the existing projection table. Older readers ignore
// entity kinds they do not understand, and no migration ledger is changed.
const savedThreadVisible = `(closed <> 0 OR EXISTS (SELECT 1 FROM agent_runtime_entities
	WHERE session_id=runtime.id AND kind='` + continuationControlKind + `' AND entity_id='control'))`

const savedThreadPhase = `CASE WHEN closed <> 0 THEN 'closed' ELSE COALESCE(
	(SELECT CASE WHEN json_valid(payload_json) THEN json_extract(payload_json,'$.phase') END
	 FROM agent_runtime_entities WHERE session_id=runtime.id AND kind='` + continuationControlKind + `' AND entity_id='control'), 'dormant') END`

const savedThreadsSelect = `SELECT ` + savedThreadColumns + `,` + savedThreadPhase + `
	FROM agent_runtime_sessions AS runtime
	WHERE ` + savedThreadVisible

const savedClosedThreadsSelect = savedThreadsSelect + `
	  AND (meta IS NULL OR NOT json_valid(meta) OR json_extract(meta, '$.source') IS NULL
	       OR json_extract(meta, '$.source') NOT IN ('workflow', 'review', 'review_summarizer'))`

const savedClosedThreadsOwner = ` AND created_by = ?
	AND EXISTS (SELECT 1 FROM workspace_members
	            WHERE workspace_id = runtime.workspace_id AND user_id = runtime.created_by)`

const savedClosedThreadsWindow = ` ORDER BY last_active_at DESC LIMIT 500`

func listSavedClosedThreads(ctx context.Context, store *state.Store, user identity.User) ([]savedClosedThread, error) {
	query := savedClosedThreadsSelect
	var args []any
	if !user.IsRoot {
		query += savedClosedThreadsOwner
		args = append(args, user.ID)
	}
	return querySavedThreadList(ctx, store.Reader, query, args...)
}

func querySavedThreadList(ctx context.Context, reader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, query string, args ...any) ([]savedClosedThread, error) {
	rows, err := reader.QueryContext(ctx, query+savedClosedThreadsWindow, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	threads := make([]savedClosedThread, 0)
	for rows.Next() {
		thread, valid, err := scanSavedClosedThread(rows)
		if err != nil {
			return nil, err
		}
		if valid {
			threads = append(threads, thread)
		}
	}
	return threads, rows.Err()
}

func scanSavedClosedThread(row interface{ Scan(...any) error }, extra ...any) (savedClosedThread, bool, error) {
	var thread savedClosedThread
	var created, active, phase string
	var meta, uiControl []byte
	var titleAuto int64
	dest := []any{&thread.ID, &thread.WorkspaceID, &thread.Provider, &thread.Title,
		&thread.CWD, &thread.Model, &thread.Effort, &thread.NativeThreadID, &thread.AccessMode,
		&thread.CreatedBy, &created, &active, &thread.LastSequence, &thread.ParentID,
		&uiControl, &meta, &titleAuto, &thread.LastTurnStatus, &thread.LastErrorClass, &thread.latestOwnedTurn, &phase}
	if err := row.Scan(append(dest, extra...)...); err != nil {
		return savedClosedThread{}, false, err
	}
	caps, known := savedCapabilitiesFor(thread.Provider)
	createdAt, err := chronotime.ParseRFC3339(created)
	activeAt, errActive := chronotime.ParseRFC3339(active)
	if !known || err != nil || errActive != nil {
		return thread, false, nil
	}
	thread.CreatedAt = createdAt
	thread.LastActiveAt = activeAt
	thread.Capabilities = caps
	switch phase {
	case "closed":
		thread.Status = "closed"
	case "ready":
		thread.Status = "idle"
	case "admitting", "working", "closing":
		thread.Status = "working"
	case "opening":
		thread.Status = "starting"
	default:
		thread.Status = "dormant"
	}
	switch thread.AccessMode {
	case "auto-accept-edits", "full-access":
	default:
		thread.AccessMode = "approval-required"
	}
	thread.LastSequence = max(0, thread.LastSequence)
	thread.TitleAuto = titleAuto != 0
	if json.Valid(meta) {
		thread.Meta = meta
	}
	if json.Valid(uiControl) {
		thread.UIControl = uiControl
	}
	if thread.LastTurnStatus != nil {
		switch *thread.LastTurnStatus {
		case "failed":
		case "completed", "interrupted":
			thread.LastErrorClass = nil
		default:
			thread.LastTurnStatus = nil
			thread.LastErrorClass = nil
		}
	} else {
		thread.LastErrorClass = nil
	}
	return thread, true, nil
}

type savedThreadCapabilities struct {
	Steer   bool     `json:"steer"`
	Images  bool     `json:"images"`
	Files   bool     `json:"files"`
	Efforts []string `json:"efforts,omitempty"`
	Plan    bool     `json:"plan"`
}

// These are static wire defaults for persisted provider labels.
func savedCapabilitiesFor(provider string) (savedThreadCapabilities, bool) {
	caps := savedThreadCapabilities{Images: true, Files: true}
	switch provider {
	case "claude", "muse":
		caps.Steer, caps.Plan = provider == "claude", provider == "claude"
		caps.Efforts = []string{"low", "medium", "high", "xhigh", "max"}
	case "codex", "pi":
		caps.Steer, caps.Plan = true, provider == "codex"
		caps.Efforts = []string{"minimal", "low", "medium", "high", "xhigh"}
	case "agy", "grok":
		caps.Steer, caps.Plan = provider == "agy", provider == "agy"
		caps.Efforts = []string{"low", "medium", "high"}
	case "gemini", "opencode":
	default:
		return savedThreadCapabilities{}, false
	}
	return caps, true
}
