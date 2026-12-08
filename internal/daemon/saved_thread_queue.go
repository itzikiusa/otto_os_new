package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/keyedlocks"
	"otto/internal/state"
	"otto/internal/threadhistory"

	"github.com/gin-gonic/gin"
)

type savedUnqueueResponse struct {
	OK bool `json:"ok"`
	savedUnqueueDraft
	Settings *savedQueuedEditSettings `json:"settings,omitempty"`
}

type savedUnqueueDraft struct {
	Text   string                 `json:"text"`
	Images []savedQueuedImage     `json:"images,omitempty"`
	Files  []savedDraftAttachment `json:"files,omitempty"`
}

type savedQueuedEditSettings struct {
	Model        *string `json:"model,omitempty"`
	Effort       *string `json:"effort,omitempty"`
	AccessMode   *string `json:"access_mode,omitempty"`
	FreshContext *bool   `json:"fresh_context,omitempty"`
	Plan         *bool   `json:"plan,omitempty"`
}

type savedQueuedImage struct {
	MIME       string  `json:"mime"`
	DataBase64 string  `json:"data_base64"`
	Name       *string `json:"name,omitempty"`
}

func savedClosedUnqueueHandler(store *state.Store, locks *keyedlocks.Locks[string], bus *events.Bus,
	authorize func(*http.Request) (auth.Context, error)) func(*gin.Context, identity.User) {
	return func(c *gin.Context, user identity.User) {
		id, ok := savedThreadPathID(c)
		if !ok {
			return
		}
		r := c.Request
		tail := strings.TrimPrefix(r.URL.EscapedPath(), savedClosedThreadsPath+"/")
		_, suffix, _ := strings.Cut(tail, "/")
		raw, _ := strings.CutPrefix(suffix, "queue/")
		queuedID, err := url.PathUnescape(raw)
		if err != nil || !utf8.ValidString(queuedID) {
			httpjson.Text(c.Writer, http.StatusBadRequest, "Invalid URL: Invalid UTF-8 in `queued_id`")
			return
		}
		lock, err := locks.Lock(r.Context(), id)
		if err != nil {
			writeSavedThreadsError(c, savedQueueWriteError())
			return
		}
		defer lock.Close()
		var response savedUnqueueResponse
		var committed []events.AgentRuntimeEvent
		err = store.WithWriteScope(r.Context(), func(ctx context.Context) error {
			current, err := authorize(r.WithContext(ctx))
			if err != nil {
				return err
			}
			if current.EffectiveUser.ID != user.ID || current.EffectiveUser.IsRoot != user.IsRoot {
				return forbidden("thread actor changed")
			}
			return store.WithWrite(ctx, func(tx *sql.Tx) error {
				response, committed, err = removeSavedQueuedPrompt(ctx, tx, user, id, queuedID)
				return err
			})
		})
		if err != nil {
			var known core.Error
			if !errors.As(err, &known) {
				err = savedQueueWriteError()
			}
			writeSavedThreadsError(c, err)
			return
		}
		if bus != nil {
			for _, event := range committed {
				_, _ = bus.Publish(event)
			}
		}
		writeJSON(c.Writer, r, http.StatusOK, response)
	}
}

func removeSavedQueuedPrompt(ctx context.Context, tx *sql.Tx, user identity.User, id, queuedID string) (savedUnqueueResponse, []events.AgentRuntimeEvent, error) {
	empty := savedUnqueueResponse{}
	row, err := continuationRowFor(ctx, tx, &user, id)
	if err != nil {
		return empty, nil, err
	}
	if !row.closed {
		return empty, nil, core.Error{Kind: core.NotFound, Detail: "runtime session not found"}
	}
	if row.fence.Phase != "dormant" || row.fence.Generation == "" {
		// An adopted row with no marker has no Go provider writer. A malformed
		// or transitional marker cannot grant the passive queue writer custody.
		var marker bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM agent_runtime_entities
			WHERE session_id=? AND kind=? AND entity_id='control')`, id, continuationControlKind).Scan(&marker); err != nil {
			return empty, nil, savedQueueWriteError()
		}
		if marker {
			return empty, nil, continuationConflict("the saved queue is owned by its runtime")
		}
	}
	var raw []byte
	var previous int64
	err = tx.QueryRowContext(ctx, `SELECT payload_json,sequence FROM agent_runtime_entities
		WHERE session_id=? AND kind='queue' AND entity_id='queue'`, id).Scan(&raw, &previous)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, nil, savedQueueMissing()
	}
	if err != nil {
		return empty, nil, savedQueueWriteError()
	}
	response, surviving, err := takeSavedQueuedPrompt(raw, queuedID)
	if err != nil {
		return empty, nil, err
	}
	public := threadhistory.SavedQueueSummaries(surviving)
	row.watermark = max(row.watermark, previous)
	if public == nil || row.watermark >= 1<<53-1 {
		return empty, nil, savedQueueWriteError()
	}
	if err := writeContinuationEntity(ctx, tx, id, "queue", "queue", row.watermark+1, surviving); err != nil {
		return empty, nil, savedQueueWriteError()
	}
	committed, err := saveThreadEvents(ctx, tx, &row, time.Now().UTC(), continuationEvent{eventType: "queue.updated",
		body: map[string]any{"queued_prompts": public}})
	if err != nil {
		return empty, nil, savedQueueWriteError()
	}
	return response, committed, nil
}

func takeSavedQueuedPrompt(raw []byte, queuedID string) (savedUnqueueResponse, json.RawMessage, error) {
	var response savedUnqueueResponse
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
		return response, nil, savedQueueWriteError()
	}
	selected := -1
	for i, item := range entries {
		var row struct {
			ID  string          `json:"id"`
			Req json.RawMessage `json:"req"`
		}
		if err := json.Unmarshal(item, &row); err != nil || row.ID == "" || len(row.Req) == 0 || row.Req[0] != '{' {
			return response, nil, savedQueueWriteError()
		}
		if row.ID == queuedID {
			if selected != -1 || json.Unmarshal(row.Req, &response.savedUnqueueDraft) != nil {
				return response, nil, savedQueueWriteError()
			}
			response.Settings = recoverSavedQueueEditSettings(row.Req)
			selected = i
		}
	}
	if selected == -1 {
		return response, nil, savedQueueMissing()
	}
	var survivors bytes.Buffer
	survivors.WriteByte('[')
	for i, item := range entries {
		if i == selected {
			continue
		}
		if survivors.Len() > 1 {
			survivors.WriteByte(',')
		}
		survivors.Write(item)
	}
	survivors.WriteByte(']')
	response.OK = true
	return response, json.RawMessage(survivors.Bytes()), nil
}

func recoverSavedQueueEditSettings(raw json.RawMessage) *savedQueuedEditSettings {
	var settings savedQueuedEditSettings
	if json.Unmarshal(raw, &settings) != nil {
		return nil
	}
	if settings.AccessMode != nil {
		switch *settings.AccessMode {
		case "approval-required", "auto-accept-edits", "full-access":
		default:
			settings.AccessMode = nil
		}
	}
	if settings.Model != nil && strings.TrimSpace(*settings.Model) == "" {
		settings.Model = nil
	}
	if settings.Effort != nil && strings.TrimSpace(*settings.Effort) == "" {
		settings.Effort = nil
	}
	if settings == (savedQueuedEditSettings{}) {
		return nil
	}
	return &settings
}

func savedQueueMissing() error {
	return core.Error{Kind: core.NotFound, Detail: "that message is no longer queued"}
}

func savedQueueWriteError() error {
	return core.Error{Kind: core.Internal, Detail: "remove saved queued message"}
}
