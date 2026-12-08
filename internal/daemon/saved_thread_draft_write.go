package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/state"

	"github.com/gin-gonic/gin"
)

const (
	savedDraftBytes           = 24 << 20
	savedDraftScopeBytes      = 64 << 20
	savedDraftActiveLimit     = 128
	savedDraftAttachmentBytes = 10 << 20
)

var savedDraftFileSchema = httpjson.Schema{Name: "PromptFile", Fields: []httpjson.Field{
	{Name: "mime", Kind: httpjson.String, Required: true},
	{Name: "name", Kind: httpjson.String, Required: true},
	{Name: "data_base64", Kind: httpjson.String, Required: true},
}}

var savedDraftContextSchema = httpjson.Schema{Name: "ComposerContext", Fields: []httpjson.Field{
	{Name: "id", Kind: httpjson.String, Required: true},
	{Name: "kind", Kind: httpjson.Enum, Variants: []string{"review-comment", "diff"}, Required: true},
	{Name: "label", Kind: httpjson.String, Required: true},
	{Name: "text", Kind: httpjson.String, Required: true},
	{Name: "url", Kind: httpjson.String, Nullable: true},
	{Name: "path", Kind: httpjson.String, Nullable: true},
	{Name: "author", Kind: httpjson.String, Nullable: true},
}}

var savedDraftContentSchema = httpjson.Schema{Name: "RuntimeDraftContent", Fields: []httpjson.Field{
	{Name: "text", Kind: httpjson.String, Default: true},
	{Name: "images", Kind: httpjson.Array, Default: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &savedDraftFileSchema}},
	{Name: "model", Kind: httpjson.String, Nullable: true, Default: true},
	{Name: "model_default", Kind: httpjson.Bool, Default: true},
	{Name: "effort", Kind: httpjson.String, Nullable: true, Default: true},
	{Name: "access_mode", Kind: httpjson.Enum, Variants: []string{"approval-required", "auto-accept-edits", "full-access"}, Nullable: true, Default: true},
	{Name: "fresh_context", Kind: httpjson.Bool, Default: true},
	{Name: "provider", Kind: httpjson.String, Nullable: true, Default: true},
	{Name: "context", Kind: httpjson.Array, Default: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &savedDraftContextSchema}},
}}

var savedDraftWriteSchema = httpjson.Schema{Name: "SaveRuntimeDraftReq", Fields: []httpjson.Field{
	{Name: "revision", Kind: httpjson.Int64, Required: true},
	{Name: "draft", Kind: httpjson.Struct, Schema: &savedDraftContentSchema, Required: true},
}}

func saveClosedDraftHandler(store *state.Store, threadQuery string, authorize func(*http.Request) (auth.Context, error)) func(*gin.Context, identity.User) {
	return func(c *gin.Context, user identity.User) {
		id, ok := savedThreadPathID(c)
		if !ok {
			return
		}
		r := c.Request
		body, ok := httpjson.DecodeLimit(c.Writer, r, savedDraftWriteSchema, savedDraftBytes)
		if !ok {
			return
		}
		revision, err := strconv.ParseInt(string(body["revision"]), 10, 64)
		if err != nil {
			writeSavedThreadsError(c, core.Error{Kind: core.Invalid, Detail: "invalid draft revision"})
			return
		}
		draft := savedComposerDraft{Images: []savedDraftAttachment{}, Context: []savedDraftContext{}}
		if err := json.Unmarshal(body["draft"], &draft); err != nil {
			writeSavedThreadsError(c, core.Error{Kind: core.Invalid, Detail: "invalid composer draft"})
			return
		}
		var result savedComposerDraftRecord
		err = store.WithWriteScope(r.Context(), func(ctx context.Context) error {
			current, err := authorize(r.WithContext(ctx))
			if err != nil {
				return err
			}
			if current.EffectiveUser.ID != user.ID || current.EffectiveUser.IsRoot != user.IsRoot {
				return forbidden("thread actor changed")
			}
			result, err = saveClosedDraft(ctx, store, user, id, revision, &draft, threadQuery)
			return err
		})
		if err != nil {
			writeSavedThreadsError(c, err)
			return
		}
		writeJSON(c.Writer, r, http.StatusOK, result)
	}
}

const expireClosedDrafts = `UPDATE runtime_composer_drafts SET payload_json=NULL,revision=revision+1
	WHERE user_id=? AND workspace_id=? AND payload_json IS NOT NULL AND updated_at < ?`
const initializeClosedDraft = `INSERT OR IGNORE INTO runtime_composer_drafts
	(user_id,workspace_id,session_id,revision,payload_json,updated_at) VALUES (?,?,?,0,NULL,?)`
const closedDraftUsage = `SELECT COALESCE(SUM(length(CAST(payload_json AS BLOB))),0),
	COUNT(CASE WHEN payload_json IS NOT NULL AND (
	 json_extract(payload_json,'$.text') != '' OR json_array_length(payload_json,'$.images') > 0
	 OR json_array_length(payload_json,'$.context') > 0 OR json_extract(payload_json,'$.fresh_context') = 1
	) THEN 1 END)
	FROM runtime_composer_drafts WHERE user_id=? AND workspace_id=? AND session_id != ?`
const updateClosedDraft = `UPDATE runtime_composer_drafts SET revision=revision+1,payload_json=?,updated_at=?
	WHERE user_id=? AND workspace_id=? AND session_id=? AND revision=?`

func saveClosedDraft(ctx context.Context, store *state.Store, user identity.User, id string, revision int64, draft *savedComposerDraft, threadQuery string) (savedComposerDraftRecord, error) {
	var record savedComposerDraftRecord
	err := store.WithWrite(ctx, func(tx *sql.Tx) error {
		thread, _, role, err := authorizedSavedThreadQuery(ctx, tx, user, id, threadQuery)
		if err != nil {
			return err
		}
		if role == auth.Viewer {
			return forbidden("requires at least editor role in this workspace")
		}
		if revision < 0 || revision == math.MaxInt64 {
			return core.Error{Kind: core.Invalid, Detail: "invalid draft revision"}
		}
		if err := validateClosedDraft(*draft); err != nil {
			return err
		}
		raw, err := orderedjson.Marshal(draft)
		if err != nil {
			return savedDraftWriteError()
		}
		if len(raw) > savedDraftBytes {
			return core.Error{Kind: core.PayloadTooLarge, Detail: "Draft exceeds 24 MiB. Remove attachments and retry."}
		}
		hasContent := draft.Text != "" || len(draft.Images) > 0 || len(draft.Context) > 0 || draft.FreshContext
		hasPreferences := draft.Model != nil || draft.ModelDefault || draft.Effort != nil || draft.AccessMode != nil || draft.Provider != nil
		var payload any
		if hasContent || hasPreferences {
			payload = string(raw)
		}
		now := time.Now()
		if _, err := tx.ExecContext(ctx, expireClosedDrafts, user.ID, thread.WorkspaceID, now.Add(-retainedDraftAge).Unix()); err != nil {
			return savedDraftWriteError()
		}
		if _, err := tx.ExecContext(ctx, initializeClosedDraft, user.ID, thread.WorkspaceID, id, now.Unix()); err != nil {
			return savedDraftWriteError()
		}
		if hasContent {
			var used, count int64
			if err := tx.QueryRowContext(ctx, closedDraftUsage, user.ID, thread.WorkspaceID, id).Scan(&used, &count); err != nil {
				return savedDraftWriteError()
			}
			if used+int64(len(raw)) > savedDraftScopeBytes || count >= savedDraftActiveLimit {
				return core.Error{Kind: core.PayloadTooLarge, Detail: "Draft storage is full (64 MiB / 128 drafts). Clear an older draft and retry."}
			}
		}
		result, err := tx.ExecContext(ctx, updateClosedDraft, payload, now.Unix(), user.ID, thread.WorkspaceID, id, revision)
		if err != nil {
			return savedDraftWriteError()
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return savedDraftWriteError()
		}
		if changed != 1 {
			return core.Error{Kind: core.Conflict, Detail: "Draft changed in another window. Reload its revision before saving."}
		}
		record.Revision = revision + 1
		if payload != nil {
			record.Draft = draft
		}
		return nil
	})
	return record, err
}

func validateClosedDraft(draft savedComposerDraft) error {
	if len(draft.Text) > 1<<20 || len(draft.Images) > 20 || len(draft.Context) > 32 {
		return core.Error{Kind: core.PayloadTooLarge, Detail: "Draft allows 1 MiB text, 20 attachments and 32 context chips."}
	}
	if draft.Model != nil {
		model := strings.TrimSpace(*draft.Model)
		if len(model) > 256 || strings.HasPrefix(model, "-") {
			return core.Error{Kind: core.Invalid, Detail: "Invalid model selection."}
		}
	}
	if draft.Effort != nil && !slices.Contains([]string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}, *draft.Effort) {
		return core.Error{Kind: core.Invalid, Detail: "Invalid model or effort selection."}
	}
	for _, item := range draft.Context {
		if len(item.ID) > 512 || len(item.Label) > 1024 || len(item.Text) > 128<<10 ||
			nullableLength(item.URL) > 4096 || nullableLength(item.Path) > 4096 || nullableLength(item.Author) > 1024 {
			return core.Error{Kind: core.PayloadTooLarge, Detail: "Review context is too large. Select a smaller excerpt."}
		}
	}
	for _, attachment := range draft.Images {
		if len(attachment.Name) > 1024 {
			return core.Error{Kind: core.PayloadTooLarge, Detail: "Draft attachment exceeds its size limit."}
		}
		if err := validateClosedDraftAttachment(attachment); err != nil {
			return err
		}
	}
	return nil
}

func nullableLength(s *string) int {
	if s == nil {
		return 0
	}
	return len(*s)
}

func validateClosedDraftAttachment(file savedDraftAttachment) error {
	if len(file.DataBase64) > 4*((savedDraftAttachmentBytes+2)/3) {
		return core.Error{Kind: core.PayloadTooLarge, Detail: "Attachment exceeds its size limit."}
	}
	switch file.MIME {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "application/pdf":
	default:
		return core.Error{Kind: core.UnsupportedMedia, Detail: "Attachments support PNG, JPEG, GIF, WebP and PDF."}
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(file.DataBase64)
	if err != nil || strings.ContainsAny(file.DataBase64, "\r\n") {
		return core.Error{Kind: core.Invalid, Detail: "Attachment has invalid base64."}
	}
	if len(decoded) > savedDraftAttachmentBytes {
		return core.Error{Kind: core.PayloadTooLarge, Detail: "Attachment exceeds 10 MiB."}
	}
	if !closedDraftAttachmentMatches(file.MIME, decoded) {
		return core.Error{Kind: core.Invalid, Detail: "Attachment content does not match its type."}
	}
	return nil
}

func closedDraftAttachmentMatches(mime string, b []byte) bool {
	switch mime {
	case "image/png":
		return bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n"))
	case "image/jpeg":
		return bytes.HasPrefix(b, []byte("\xff\xd8\xff"))
	case "image/gif":
		return bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a"))
	case "image/webp":
		return len(b) >= 12 && bytes.HasPrefix(b, []byte("RIFF")) && string(b[8:12]) == "WEBP"
	default: // the MIME whitelist before this call leaves only PDF
		return bytes.HasPrefix(b, []byte("%PDF-"))
	}
}

func savedDraftWriteError() error {
	return core.Error{Kind: core.Internal, Detail: "save closed composer draft"}
}
