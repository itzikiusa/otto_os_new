package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"

	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/serdejson"
	"otto/internal/state"

	"github.com/gin-gonic/gin"
)

var savedThreadEditSchema = httpjson.Schema{
	Name: "UpdateRuntimeSessionReq",
	Fields: []httpjson.Field{
		{Name: "title", Kind: httpjson.String, Nullable: true},
		{Name: "meta", Kind: serdejson.Map, Nullable: true, Element: &httpjson.Field{Kind: httpjson.Value}},
	},
}

func savedClosedThreadEditHandler(store *state.Store, authorizeFresh func(*http.Request) (auth.Context, error), lifecycle savedThreadLifecycleActions) func(*gin.Context, identity.User) {
	return func(c *gin.Context, user identity.User) {
		id, ok := savedThreadPathID(c)
		if !ok {
			return
		}
		body, ok := httpjson.Decode(c.Writer, c.Request, savedThreadEditSchema)
		if !ok {
			return
		}
		title := httpjson.StringField(body, "title")
		meta := body["meta"]
		if string(meta) == "null" {
			meta = nil
		}
		var thread savedClosedThread
		ctx := c.Request.Context()
		var err error
		if authorizeFresh == nil {
			thread, err = editSavedClosedThread(ctx, store, user, id, title, meta, false)
		} else {
			err = store.WithWriteScope(ctx, func(ctx context.Context) error {
				current, err := authorizeFresh(c.Request.WithContext(ctx))
				if err != nil {
					return err
				}
				if current.EffectiveUser.ID != user.ID || current.EffectiveUser.IsRoot != user.IsRoot {
					return forbidden("thread actor changed")
				}
				thread, err = editSavedClosedThread(ctx, store, user, id, title, meta, true)
				return err
			})
		}
		if err != nil {
			writeSavedThreadsError(c, err)
			return
		}
		thread.LifecycleActions = lifecycle
		writeJSON(c.Writer, c.Request, http.StatusOK, thread)
	}
}

const updateSavedThreadTitle = `UPDATE agent_runtime_sessions AS runtime SET title=?, title_auto=0 WHERE id=? AND ` + savedThreadVisible
const updateSavedThreadMeta = `UPDATE agent_runtime_sessions AS runtime
	SET meta=json_patch(COALESCE(meta,'{}'),?) WHERE id=? AND ` + savedThreadVisible

func editSavedClosedThread(ctx context.Context, store *state.Store, user identity.User, id string, title *string, meta json.RawMessage,
	ownedFreshOnly bool) (savedClosedThread, error) {
	var result savedClosedThread
	err := store.WithWrite(ctx, func(tx *sql.Tx) error {
		thread, _, role, err := authorizedSavedClosedThread(ctx, tx, user, id)
		if err != nil {
			return err
		}
		var idleSeenAt *chronotime.Time
		if ownedFreshOnly {
			readyEdit := title != nil && meta == nil
			if thread.Status == "idle" && meta != nil {
				readyEdit = idleThreadPinOrHistory(meta)
				if !readyEdit && title == nil && user.ID == thread.CreatedBy {
					if mark, ok := idleThreadSeenMark(meta); ok {
						idleSeenAt = &mark
						readyEdit = true
					}
				}
			}
			if err := requireOwnedThreadForEdit(ctx, tx, thread, readyEdit); err != nil {
				return err
			}
		}
		if title == nil && meta == nil {
			return core.Error{Kind: core.Invalid, Detail: "give a title and/or meta"}
		}
		if meta != nil {
			if err := validateSavedThreadMeta(meta); err != nil {
				return err
			}
			if role == auth.Viewer {
				return forbidden("requires at least editor role in this workspace")
			}
		}
		if idleSeenAt != nil && savedThreadSeenAtLeast(thread.Meta, *idleSeenAt) {
			result = thread
			return nil
		}
		if title != nil {
			normalized := strings.TrimSpace(*title)
			if normalized == "" {
				return core.Error{Kind: core.Invalid, Detail: "title is empty"}
			}
			if _, err := tx.ExecContext(ctx, updateSavedThreadTitle, normalized, id); err != nil {
				return savedThreadEditError()
			}
		}
		if meta != nil {
			if _, err := tx.ExecContext(ctx, updateSavedThreadMeta, string(meta), id); err != nil {
				return savedThreadEditError()
			}
		}
		result, _, _, err = authorizedSavedClosedThread(ctx, tx, user, id)
		if meta != nil && string(result.Meta) == "{}" {
			result.Meta = nil
		}
		return err
	})
	return result, err
}

func requireOwnedThreadForEdit(ctx context.Context, tx *sql.Tx, thread savedClosedThread, readyEdit bool) error {
	var phase string
	switch {
	case thread.Status == "closed":
		phase = "dormant"
	case thread.Status == "idle" && readyEdit:
		phase = "ready"
	default:
		return continuationConflict("close this thread before editing its saved metadata")
	}
	var owned bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM agent_runtime_entities WHERE session_id=? AND kind=? AND entity_id='control'
		AND CASE WHEN json_valid(payload_json) THEN
			json_extract(payload_json,'$.phase')=? AND json_type(payload_json,'$.generation')='text'
			AND json_extract(payload_json,'$.generation')<>''
		ELSE 0 END)`, thread.ID, continuationControlKind, phase).Scan(&owned); err != nil {
		return savedThreadEditError()
	}
	if !owned {
		return continuationConflict("thread metadata is read only")
	}
	return nil
}

// Pin and History only affect the list and keep their existing edit policy.
func idleThreadPinOrHistory(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) == 0 {
		return false
	}
	for key := range fields {
		if key != "thread_pinned" && key != "thread_history" {
			return false
		}
	}
	return true
}

// An automatic seen mark is one non-null field from the known owner. Mixed
// idle metadata edits and explicit clearing continue to require a closed row.
func idleThreadSeenMark(raw json.RawMessage) (chronotime.Time, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 1 {
		return chronotime.Time{}, false
	}
	return parseSavedThreadSeen(fields["thread_seen_at"])
}

func savedThreadSeenAtLeast(raw json.RawMessage, mark chronotime.Time) bool {
	var stored struct {
		Seen json.RawMessage `json:"thread_seen_at"`
	}
	if json.Unmarshal(raw, &stored) != nil {
		return false
	}
	when, ok := parseSavedThreadSeen(stored.Seen)
	return ok && !when.Before(mark)
}

func parseSavedThreadSeen(raw json.RawMessage) (chronotime.Time, bool) {
	var stamp string
	if json.Unmarshal(raw, &stamp) != nil {
		return chronotime.Time{}, false
	}
	at, err := chronotime.ParseRFC3339(stamp)
	return at, err == nil
}

func validateSavedThreadMeta(raw json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) == 0 {
		return core.Error{Kind: core.Invalid, Detail: "meta is empty"}
	}
	for key, value := range fields {
		switch key {
		case "thread_pinned", "thread_history":
			if string(value) == "true" || string(value) == "false" || string(value) == "null" {
				continue
			}
		case "thread_seen_at":
			if string(value) == "null" {
				continue
			}
			if _, ok := parseSavedThreadSeen(value); ok {
				continue
			}
		default:
			return core.Error{Kind: core.Invalid, Detail: "meta." + key + " is not a client-owned thread key (thread_pinned, thread_history, thread_seen_at)"}
		}
		return core.Error{Kind: core.Invalid, Detail: "meta." + key + " has the wrong type"}
	}
	return nil
}

func savedThreadEditError() error {
	return core.Error{Kind: core.Internal, Detail: "edit saved closed thread"}
}
