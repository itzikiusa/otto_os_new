package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/keyedlocks"
	"otto/internal/state"
	"otto/internal/threadhistory"
)

// SavedThreadProvider is a trusted boot input. It must call admit immediately
// before spawning or admitting a turn, and stop if admit refuses. Resume must
// acknowledge the exact retained key and refuse any fresh or active-writer
// fallback. The adapter owns provider-specific custody and process isolation.
type SavedThreadProvider interface {
	Resume(ctx context.Context, saved SavedThreadResume, admit func() error) (SavedThreadConnection, error)
}

type SavedThreadResume struct {
	ID, Owner, Workspace, Provider, NativeThreadID string
	CWD, Model, Effort, AccessMode                 string
}

// Start returns only after provider admission. Result waits for that same
// turn. It honors its context; Close quiesces and reaps the owned connection.
type SavedThreadConnection interface {
	NativeThreadID() string
	Start(ctx context.Context, text string, admit func() error) (SavedThreadResult, error)
	Close() error
}

type SavedThreadResult func(context.Context) (string, error)

type retainedProvider struct {
	SavedThreadResume
	generation     string
	connection     SavedThreadConnection
	closeRequested bool // Protected by the thread lock or executor shutdown.
	stopped        bool
}

type savedThreadExecutor struct {
	store   *state.Store
	adapter SavedThreadProvider
	bus     *events.Bus
	life    context.Context
	cancel  context.CancelFunc

	locks keyedlocks.Locks[string]
	mu    sync.Mutex // lifecycle registration; keyed locks protect each turn and its connection
	work  sync.WaitGroup
	live  sync.Map
}

func newSavedThreadExecutor(ctx context.Context, store *state.Store, adapter SavedThreadProvider, bus *events.Bus) *savedThreadExecutor {
	life, cancel := context.WithCancel(ctx)
	return &savedThreadExecutor{store: store, adapter: adapter, bus: bus, life: life, cancel: cancel}
}

func (e *savedThreadExecutor) begin() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.life.Err() != nil {
		return false
	}
	e.work.Add(1)
	return true
}

func (e *savedThreadExecutor) close() {
	e.mu.Lock()
	e.cancel()
	e.mu.Unlock()
	e.work.Wait()
	e.live.Range(func(key, value any) bool {
		e.retire(key.(string), value.(*retainedProvider))
		return true
	})
}

func (e *savedThreadExecutor) retire(id string, live *retainedProvider) {
	if live.closeRequested {
		_ = e.finishOwnedClose(live)
		return
	}
	e.live.CompareAndDelete(id, live)
	// If the adapter could not quiesce the transport, preserve the busy fence.
	if live.connection.Close() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = e.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE agent_runtime_entities SET payload_json=json_set(payload_json,'$.phase','dormant')
			WHERE session_id=? AND kind=? AND entity_id='control' AND json_extract(payload_json,'$.generation')=?
			  AND json_extract(payload_json,'$.phase') IN ('opening','ready')`,
			id, continuationControlKind, live.generation)
		return err
	})
}

func readRetainedRoute(thread savedClosedThread) (SavedThreadResume, error) {
	meta := map[string]json.RawMessage{}
	if thread.Meta != nil && json.Unmarshal(thread.Meta, &meta) != nil {
		return SavedThreadResume{}, continuationConflict("invalid saved thread routing")
	}
	// This entry owns ordinary built-in conversations. Engine and managed
	// routing must remain with a provider adapter qualified for those options.
	for key, raw := range meta {
		switch key {
		case "thread_seen_at", "thread_pinned", "thread_history":
		case "last_turn_started_at", "last_turn_ended_at":
			// The preceding runtime stored these display timestamps with the
			// turn outcome. They do not participate in provider routing.
			var stamp string
			if err := json.Unmarshal(raw, &stamp); err != nil {
				return SavedThreadResume{}, continuationConflict("invalid saved thread timing")
			}
			if _, err := chronotime.ParseRFC3339(stamp); err != nil {
				return SavedThreadResume{}, continuationConflict("invalid saved thread timing")
			}
		default:
			return SavedThreadResume{}, continuationConflict("this saved thread requires its existing runtime")
		}
	}
	if thread.ParentID != nil || thread.CWD == "" || thread.NativeThreadID == nil || *thread.NativeThreadID == "" {
		return SavedThreadResume{}, continuationConflict("saved provider identity is unavailable")
	}
	value := func(v *string) string {
		if v != nil {
			return *v
		}
		return ""
	}
	return SavedThreadResume{ID: thread.ID, Workspace: thread.WorkspaceID, Owner: thread.CreatedBy, Provider: thread.Provider,
		NativeThreadID: *thread.NativeThreadID, CWD: thread.CWD, Model: value(thread.Model), Effort: value(thread.Effort),
		AccessMode: thread.AccessMode}, nil
}

func (e *savedThreadExecutor) publish(rows []events.AgentRuntimeEvent) {
	if e.bus == nil {
		return
	}
	for _, row := range rows {
		_, _ = e.bus.Publish(row)
	}
}

func (e *savedThreadExecutor) fence(ctx context.Context, tx *sql.Tx, user *identity.User, saved SavedThreadResume, want threadFence) (continuationRow, error) {
	row, err := continuationRowFor(ctx, tx, user, saved.ID)
	if err != nil {
		return row, err
	}
	match, err := readRetainedRoute(row.savedClosedThread)
	if err != nil {
		return row, err
	}
	if match != saved || row.fence != want {
		return row, continuationConflict("saved thread generation changed")
	}
	return row, nil
}

func (e *savedThreadExecutor) ownedContext(request context.Context) (context.Context, func()) {
	ctx, cancel := context.WithTimeout(request, 20*time.Second)
	unregister := context.AfterFunc(e.life, cancel)
	return ctx, func() { unregister(); cancel() }
}

func (e *savedThreadExecutor) reopen(ctx context.Context, user identity.User, id string, reauthorize func(context.Context) error) (savedClosedThread, error) {
	var row continuationRow
	var spec SavedThreadResume
	generation := core.NewID()
	opening := threadFence{Generation: generation, Phase: "opening"}
	existing := false
	err := e.withThreadWriteAuthority(ctx, reauthorize, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		row, err = continuationRowFor(ctx, tx, &user, id)
		if err != nil {
			return err
		}
		spec, err = readRetainedRoute(row.savedClosedThread)
		if err != nil {
			return err
		}
		if row.fence.Phase == "closing" {
			return continuationConflict("thread close has not settled")
		}
		if value, ok := e.live.Load(id); ok {
			live := value.(*retainedProvider)
			if live.SavedThreadResume != spec || live.generation != row.fence.Generation {
				return continuationConflict("saved thread generation changed")
			}
			existing = true
			return nil
		}
		if row.fence.Phase != "" && row.fence.Phase != "dormant" {
			return continuationConflict("another or unconfirmed generation owns this thread")
		}
		if err := checkSavedQueueEmpty(ctx, tx, id); err != nil {
			return err
		}
		if row.watermark > 1<<53-16 {
			return continuationConflict("saved thread sequence limit reached")
		}
		return setThreadFence(ctx, tx, id, opening)
	})
	if err != nil || existing {
		return row.savedClosedThread, err
	}

	var admitted atomic.Bool
	connection, err := e.adapter.Resume(ctx, spec, func() error {
		// A structured adapter checks both process spawn and the later
		// thread/resume stdio write against the same opening generation.
		err := e.withThreadWriteAuthority(ctx, reauthorize, func(ctx context.Context, tx *sql.Tx) error {
			_, err := e.fence(ctx, tx, &user, spec, opening)
			return err
		})
		if err == nil {
			admitted.Store(true)
		}
		return err
	})
	if err == nil && (connection == nil || !admitted.Load() || connection.NativeThreadID() != spec.NativeThreadID) {
		err = continuationConflict("provider did not acknowledge the retained conversation")
	}
	var changes []events.AgentRuntimeEvent
	if err == nil {
		err = e.withThreadWriteAuthority(ctx, reauthorize, func(ctx context.Context, tx *sql.Tx) error {
			var err error
			row, err = e.fence(ctx, tx, &user, spec, opening)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE agent_runtime_sessions SET closed=0 WHERE id=?`, id); err != nil {
				return err
			}
			now := time.Now().UTC()
			changes, err = e.saveEvents(ctx, tx, &row, now, providerSessionEvent(spec, "ready", now.Format(time.RFC3339Nano)))
			if err != nil {
				return err
			}
			if err := setThreadFence(ctx, tx, id, threadFence{generation, "ready"}); err != nil {
				return err
			}
			row.Status = "idle"
			row.LastActiveAt, _ = chronotime.ParseRFC3339(now.Format(time.RFC3339Nano))
			return nil
		})
	}
	live := &retainedProvider{SavedThreadResume: spec, generation: generation, connection: connection}
	if err != nil {
		if connection != nil {
			e.retire(id, live)
		} else {
			// A failed Resume with no returned handle must have already reaped
			// its attempted transport. The durable opening marker is retired.
			e.releaseOpening(id, generation)
		}
		return savedClosedThread{}, err
	}
	e.live.Store(id, live)
	e.publish(changes)
	return row.savedClosedThread, nil
}

func (e *savedThreadExecutor) releaseOpening(id, generation string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = e.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE agent_runtime_entities SET payload_json=json_set(payload_json,'$.phase','dormant')
			WHERE session_id=? AND kind=? AND entity_id='control'
			  AND json_extract(payload_json,'$.generation')=? AND json_extract(payload_json,'$.phase')='opening'`,
			id, continuationControlKind, generation)
		return err
	})
}

type savedContinuationPrompt struct {
	Text           string
	Delivery       *string
	Model          *string
	Effort         *string
	AccessMode     *string
	Provider       *string
	FreshContext   bool
	Plan           bool
	StopBackground bool
	hasAttachments bool
}

var savedContinuationPromptSchema = httpjson.Schema{Name: "RuntimePromptReq", Fields: []httpjson.Field{
	{Name: "text", Kind: httpjson.String, Required: true},
	{Name: "delivery", Kind: httpjson.String, Nullable: true},
	{Name: "model", Kind: httpjson.String, Nullable: true},
	{Name: "effort", Kind: httpjson.String, Nullable: true},
	{Name: "access_mode", Kind: httpjson.String, Nullable: true},
	{Name: "provider", Kind: httpjson.String, Nullable: true},
	{Name: "fresh_context", Kind: httpjson.Bool},
	{Name: "plan", Kind: httpjson.Bool},
	{Name: "stop_background", Kind: httpjson.Bool},
	{Name: "images", Kind: httpjson.Array, Element: &httpjson.Field{Kind: httpjson.Value}},
	{Name: "files", Kind: httpjson.Array, Element: &httpjson.Field{Kind: httpjson.Value}},
}}

func (p savedContinuationPrompt) validate(s SavedThreadResume) error {
	if strings.TrimSpace(p.Text) == "" || len(p.Text) > 256*1024 {
		return core.Error{Kind: core.Invalid, Detail: "invalid prompt text"}
	}
	equal := func(request *string, saved string) bool { return request == nil || *request == saved }
	if p.FreshContext || p.Plan || p.StopBackground || p.hasAttachments || p.Provider != nil ||
		!equal(p.Model, s.Model) || !equal(p.Effort, s.Effort) || !equal(p.AccessMode, s.AccessMode) ||
		(p.Delivery != nil && *p.Delivery != "queue") {
		return core.Error{Kind: core.Invalid, Detail: "this continuation only accepts an ordinary same-provider text turn"}
	}
	return nil
}

type savedPromptAdmission struct {
	TurnID   string `json:"turn_id"`
	Sequence int64  `json:"sequence"`
}

type savedRunningTurn struct {
	id                   string
	ordinal, itemOrdinal int64
	startedAt            string
}

func (t savedRunningTurn) event(status string, ended any) continuationEvent {
	return continuationEvent{"provider_turn.updated", "turn", t.id, "provider_turn",
		map[string]any{"id": t.id, "ordinal": t.ordinal, "status": status, "started_at": t.startedAt, "completed_at": ended}}
}

func (t savedRunningTurn) item(kind, text, at string, ordinal int64) continuationEvent {
	id := core.NewID()
	item := map[string]any{"id": id, "turn_id": t.id, "ordinal": ordinal, "type": kind, "text": text,
		"status": "completed", "title": nil, "started_at": at, "completed_at": at, "updated_at": at}
	if kind == "assistant_message" {
		item["message_id"] = id
		item["streaming"] = false
	}
	return continuationEvent{"turn_item.updated", "turn_item", id, "turn_item", item}
}

func (e *savedThreadExecutor) prompt(ctx context.Context, user identity.User, id string, input savedContinuationPrompt,
	reauthorize func(context.Context) error) (savedPromptAdmission, error) {
	value, ok := e.live.Load(id)
	if !ok {
		return savedPromptAdmission{}, continuationConflict("reopen this saved thread before sending")
	}
	live := value.(*retainedProvider)
	if err := input.validate(live.SavedThreadResume); err != nil {
		return savedPromptAdmission{}, err
	}
	ready, admitting := threadFence{live.generation, "ready"}, threadFence{live.generation, "admitting"}
	if err := e.withThreadWriteAuthority(ctx, reauthorize, func(ctx context.Context, tx *sql.Tx) error {
		_, err := e.fence(ctx, tx, &user, live.SavedThreadResume, ready)
		return err
	}); err != nil {
		return savedPromptAdmission{}, err
	}
	var turn savedRunningTurn
	var decision, permitted atomic.Bool
	result, err := live.connection.Start(ctx, input.Text, func() error {
		if decision.Swap(true) {
			return continuationConflict("duplicate prompt admission")
		}
		err := e.withThreadWriteAuthority(ctx, reauthorize, func(ctx context.Context, tx *sql.Tx) error {
			row, err := e.fence(ctx, tx, &user, live.SavedThreadResume, ready)
			if err != nil {
				return err
			}
			if err := checkSavedQueueEmpty(ctx, tx, id); err != nil {
				return err
			}
			if row.watermark > 1<<53-16 {
				return continuationConflict("saved thread sequence limit reached")
			}
			turn.ordinal, turn.itemOrdinal, err = nextSavedOrdinals(ctx, tx, id)
			if err != nil {
				return err
			}
			return setThreadFence(ctx, tx, id, admitting)
		})
		permitted.Store(err == nil)
		return err
	})
	if err != nil || result == nil || !permitted.Load() {
		if permitted.Load() || err == nil {
			e.retire(id, live)
		}
		if err == nil {
			err = continuationConflict("provider did not acknowledge turn admission")
		}
		return savedPromptAdmission{}, err
	}
	// Once Start acknowledged an admitted prompt, commit under the owned
	// lifetime even if the HTTP peer is gone. No request retries this admission.
	saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	now := time.Now().UTC()
	turn.id = core.NewID()
	turn.startedAt = now.Format(time.RFC3339Nano)
	var changes []events.AgentRuntimeEvent
	var sequence int64
	err = e.store.WithWrite(saveCtx, func(tx *sql.Tx) error {
		row, err := e.fence(saveCtx, tx, nil, live.SavedThreadResume, admitting)
		if err != nil {
			return err
		}
		sequence = row.watermark + 1
		changes, err = e.saveEvents(saveCtx, tx, &row, now, turn.event("running", nil),
			turn.item("user_message", input.Text, turn.startedAt, turn.itemOrdinal), providerSessionEvent(live.SavedThreadResume, "running", turn.startedAt))
		if err != nil {
			return err
		}
		return setThreadFence(saveCtx, tx, id, threadFence{live.generation, "working"})
	})
	if err != nil {
		e.retire(id, live)
		return savedPromptAdmission{}, err
	}
	e.publish(changes)
	// The HTTP handler already owns a work reference, preventing shutdown
	// Wait from running concurrently with an Add from an unregistered request.
	e.work.Add(1)
	go e.finish(id, live, turn, result)
	return savedPromptAdmission{TurnID: turn.id, Sequence: sequence}, nil
}

func (e *savedThreadExecutor) finish(id string, live *retainedProvider, turn savedRunningTurn, result SavedThreadResult) {
	defer e.work.Done()
	answer, resultErr := result(e.life)
	status := "completed"
	var failure any
	if resultErr != nil || len(answer) > 1024*1024 {
		status, failure = "failed", "provider"
		if e.life.Err() != nil || errors.Is(resultErr, context.Canceled) {
			status, failure = "interrupted", nil
		}
	}
	keepConnection := status == "completed" ||
		(errors.Is(resultErr, errSavedThreadTurnInterrupted) && e.life.Err() == nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	lock, err := e.locks.Lock(ctx, id)
	if err != nil {
		return
	}
	defer lock.Close()
	now := time.Now().UTC()
	at := now.Format(time.RFC3339Nano)
	var changes []events.AgentRuntimeEvent
	err = e.store.WithWrite(ctx, func(tx *sql.Tx) error {
		// Settlement belongs to the admitted generation, not to the HTTP
		// caller or a still-valid membership. Fanout checks current visibility.
		row, err := e.fence(ctx, tx, nil, live.SavedThreadResume,
			threadFence{live.generation, "working"})
		if err != nil {
			return err
		}
		terminal := continuationEvent{eventType: "turn.terminal", body: map[string]any{"turn_id": turn.id, "status": status}}
		final := []continuationEvent{turn.event(status, at)}
		if status == "completed" && answer != "" {
			final = append(final, turn.item("assistant_message", answer, at, turn.itemOrdinal+1))
		}
		phase := "ready"
		if !keepConnection {
			phase = "stopped"
		}
		final = append(final, providerSessionEvent(live.SavedThreadResume, phase, at), terminal)
		changes, err = e.saveEvents(ctx, tx, &row, now, final...)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE agent_runtime_sessions SET last_turn_status=?,last_error_class=? WHERE id=?`,
			status, failure, id); err != nil {
			return err
		}
		return setThreadFence(ctx, tx, id, threadFence{live.generation, "ready"})
	})
	if err != nil {
		e.retire(id, live)
		return
	}
	e.publish(changes)
	if !keepConnection {
		e.retire(id, live)
	}
}

func (e *savedThreadExecutor) action(reopen bool, recheck func(*http.Request) (auth.Context, error)) func(*gin.Context, identity.User) {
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
		// Authorize before exposing busy/ready state or parsing the payload.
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
		freshAuthorization := func(ctx context.Context) error {
			fresh, err := recheck(c.Request.WithContext(ctx))
			if err == nil && (fresh.EffectiveUser.ID != user.ID || fresh.EffectiveUser.IsRoot != user.IsRoot) {
				return forbidden("thread actor changed")
			}
			return err
		}

		var response any
		var err error
		code := http.StatusOK
		if reopen {
			response, err = e.reopen(ctx, user, id, freshAuthorization)
		} else {
			body, ok := httpjson.Decode(c.Writer, c.Request, savedContinuationPromptSchema)
			if !ok {
				return
			}
			input := decodeSavedContinuationPrompt(body)
			response, err = e.prompt(ctx, user, id, input, freshAuthorization)
			code = http.StatusAccepted
		}
		if err != nil {
			writeSavedThreadsError(c, sanitizeContinuationError(err))
			return
		}
		writeJSON(c.Writer, c.Request, code, response)
	}
}

func sanitizeContinuationError(err error) error {
	var typed core.Error
	if errors.As(err, &typed) {
		return typed
	}
	return continuationStoreError()
}

func decodeSavedContinuationPrompt(body map[string]json.RawMessage) savedContinuationPrompt {
	str := func(key string) *string { return httpjson.StringField(body, key) }
	flag := func(key string) bool { return string(body[key]) == "true" }
	text := str("text")
	out := savedContinuationPrompt{Delivery: str("delivery"), Model: str("model"), Effort: str("effort"),
		AccessMode: str("access_mode"), Provider: str("provider"), FreshContext: flag("fresh_context"),
		Plan: flag("plan"), StopBackground: flag("stop_background")}
	if text != nil {
		out.Text = *text
	}
	for _, key := range []string{"images", "files"} {
		var items []json.RawMessage
		if raw := body[key]; raw != nil && (json.Unmarshal(raw, &items) != nil || len(items) != 0) {
			out.hasAttachments = true
		}
	}
	return out
}
