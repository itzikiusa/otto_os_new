package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/mcp/caller"
	"otto/internal/state"

	"github.com/gin-gonic/gin"
)

const retainedDraftAge = 30 * 24 * time.Hour
const savedDraftThreadByID = savedThreadSelectByID + "runtime.closed <> 0"
const freshOwnedDraftThreadByID = savedThreadSelectByID + `EXISTS (
	SELECT 1 FROM agent_runtime_entities WHERE session_id=runtime.id AND kind='` + continuationControlKind + `'
	AND entity_id='control' AND CASE WHEN json_valid(payload_json)
		THEN json_type(payload_json,'$.generation')='text' AND json_extract(payload_json,'$.generation')<>'' ELSE 0 END)`

func savedDraftPersonAuthorization(authorize func(*http.Request) (auth.Context, error)) func(*http.Request) (auth.Context, error) {
	return func(r *http.Request) (auth.Context, error) {
		credential, err := authorize(r)
		if err == nil && !caller.IsHuman(credential) {
			err = forbidden("a person signed in to Otto must do this — an agent session's, MCP or share credential cannot")
		}
		return credential, err
	}
}

const savedClosedComposerDraft = `SELECT
	CASE WHEN payload_json IS NOT NULL AND updated_at < ? THEN revision + 1 ELSE revision END,
	CASE WHEN updated_at >= ? THEN payload_json ELSE NULL END
	FROM runtime_composer_drafts WHERE user_id=? AND workspace_id=? AND session_id=?`

type savedComposerDraftRecord struct {
	Revision int64               `json:"revision"`
	Draft    *savedComposerDraft `json:"draft"`
}

type savedComposerDraft struct {
	Text         string                 `json:"text"`
	Images       []savedDraftAttachment `json:"images"`
	Model        *string                `json:"model"`
	ModelDefault bool                   `json:"model_default,omitempty"`
	Effort       *string                `json:"effort"`
	AccessMode   *string                `json:"access_mode"`
	FreshContext bool                   `json:"fresh_context"`
	Provider     *string                `json:"provider,omitempty"`
	Context      []savedDraftContext    `json:"context"`
}

type savedDraftAttachment struct {
	MIME       string `json:"mime"`
	Name       string `json:"name"`
	DataBase64 string `json:"data_base64"`
}

type savedDraftContext struct {
	ID     string  `json:"id"`
	Kind   string  `json:"kind"`
	Label  string  `json:"label"`
	Text   string  `json:"text"`
	URL    *string `json:"url,omitempty"`
	Path   *string `json:"path,omitempty"`
	Author *string `json:"author,omitempty"`
}

func savedClosedDraftHandler(store *state.Store, threadQuery string) func(*gin.Context, identity.User) {
	return func(c *gin.Context, user identity.User) {
		id, ok := savedThreadPathID(c)
		if !ok {
			return
		}
		r := c.Request
		fail := func() {
			writeSavedThreadsError(c, core.Error{Kind: core.Internal, Detail: "read saved composer draft"})
		}
		tx, err := store.Reader.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			fail()
			return
		}
		defer tx.Rollback()
		thread, _, _, err := authorizedSavedThreadQuery(r.Context(), tx, user, id, threadQuery)
		if err != nil {
			writeSavedThreadsError(c, err)
			return
		}
		cutoff := time.Now().Add(-retainedDraftAge).Unix()
		var result savedComposerDraftRecord
		var raw []byte
		err = tx.QueryRowContext(r.Context(), savedClosedComposerDraft, cutoff, cutoff, user.ID, thread.WorkspaceID, thread.ID).
			Scan(&result.Revision, &raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			fail()
			return
		}
		if raw != nil {
			draft := &savedComposerDraft{Images: []savedDraftAttachment{}, Context: []savedDraftContext{}}
			if err := json.Unmarshal(raw, &draft); err != nil || draft == nil {
				fail()
				return
			}
			result.Draft = draft
		}
		writeJSON(c.Writer, r, http.StatusOK, result)
	}
}
