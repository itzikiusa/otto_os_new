package daemon

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/product"
	"otto/internal/state"

	"github.com/gin-gonic/gin"
)

const savedAttachmentLimit = 10 * 1024 * 1024

// Serialized user-message metadata grants access to a stored attachment ID,
// independent of paths, names or MIME supplied in a request.
const savedAttachmentMIME = `WITH saved AS (
	SELECT CASE WHEN json_valid(payload_json) THEN payload_json ELSE '{}' END AS payload
	FROM agent_runtime_entities WHERE session_id = ? AND kind = 'turn_item'
)
SELECT DISTINCT json_extract(CASE WHEN attachment.type='object' THEN attachment.value ELSE '{}' END, '$.mime')
FROM saved, json_each(saved.payload, '$.attachments') AS attachment
WHERE json_extract(saved.payload, '$.type')='user_message'
  AND json_extract(CASE WHEN attachment.type='object' THEN attachment.value ELSE '{}' END, '$.id')=?
LIMIT 2`

func savedClosedAttachmentHandler(store *state.Store) func(*gin.Context, identity.User) {
	return func(c *gin.Context, user identity.User) {
		id, ok := savedThreadPathID(c)
		if !ok {
			return
		}
		tail := strings.TrimPrefix(c.Request.URL.EscapedPath(), savedClosedThreadsPath+"/")
		_, suffix, _ := strings.Cut(tail, "/")
		raw, _ := strings.CutPrefix(suffix, "attachments/")
		attachment, err := url.PathUnescape(raw)
		if err != nil || !savedAttachmentSegment(id) || !savedAttachmentSegment(attachment) {
			writeSavedThreadsError(c, savedAttachmentMissing())
			return
		}
		ctx := c.Request.Context()
		mime, err := lookupSavedAttachment(ctx, store, user, id, attachment)
		if err != nil {
			writeSavedThreadsError(c, err)
			return
		}
		base, err := ownedStateDirectory(ctx, store)
		if err != nil {
			writeSavedThreadsError(c, savedThreadReadError())
			return
		}
		data, err := readSavedAttachmentFile(base, id, attachment, mime, savedAttachmentLimit)
		if err != nil {
			writeSavedThreadsError(c, savedAttachmentMissing())
			return
		}
		writeSavedAttachmentBytes(c, data, mime)
	}
}

func writeSavedAttachmentBytes(c *gin.Context, data []byte, mime string) {
	c.Header("Content-Type", mime)
	c.Header("Content-Security-Policy", "sandbox")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Length", strconv.Itoa(len(data)))
	c.Status(http.StatusOK)
	if c.Request.Method != http.MethodHead {
		_, _ = c.Writer.Write(data)
	}
}

func lookupSavedAttachment(ctx context.Context, store *state.Store, user identity.User, id, attachment string) (string, error) {
	tx, err := store.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", savedThreadReadError()
	}
	defer tx.Rollback()
	thread, _, _, err := authorizedSavedThread(ctx, tx, user, id, store.IsExistingRelease())
	if err != nil {
		return "", err
	}
	if thread.Status != "closed" && thread.Status != "dormant" {
		return "", core.Error{Kind: core.NotFound, Detail: "runtime session not found"}
	}
	return lookupSavedAttachmentMIME(ctx, tx, thread.ID, attachment)
}

func lookupSavedAttachmentMIME(ctx context.Context, tx *sql.Tx, id, attachment string) (string, error) {
	rows, err := tx.QueryContext(ctx, savedAttachmentMIME, id, attachment)
	if err != nil {
		return "", savedThreadReadError()
	}
	defer rows.Close()
	missing := core.Error{Kind: core.NotFound, Detail: "no such attachment"}
	if !rows.Next() {
		if rows.Err() != nil {
			return "", savedThreadReadError()
		}
		return "", missing
	}
	var mime sql.NullString
	if err := rows.Scan(&mime); err != nil {
		return "", savedThreadReadError()
	}
	if rows.Next() {
		return "", missing
	}
	if rows.Err() != nil {
		return "", savedThreadReadError()
	}
	switch mime.String {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "application/pdf":
		return mime.String, nil
	default:
		return "", missing
	}
}

func savedAttachmentSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, ch := range s {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' ||
			ch >= '0' && ch <= '9' || ch == '-' || ch == '_' || ch == '.') {
			return false
		}
	}
	return true
}

func readSavedAttachmentFile(base, thread, attachment, mime string, limit int64) ([]byte, error) {
	file, err := openSavedThreadAttachment(base, thread, attachment)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, os.ErrNotExist
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit || !product.AttachmentSniffOK(mime, data) {
		return nil, errors.New("saved attachment no longer matches its metadata")
	}
	return data, nil
}

func savedAttachmentMissing() error {
	return core.Error{Kind: core.NotFound, Detail: "the attachment is gone"}
}
