package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
	"otto/internal/threadhistory"

	"github.com/gin-gonic/gin"
)

const savedToolImageLimit = 25 << 20

type savedToolImageRef struct {
	attachment string
	mime       string
}

func savedClosedToolImageHandler(store *state.Store) func(*gin.Context, identity.User) {
	return func(c *gin.Context, user identity.User) {
		id, ok := savedThreadPathID(c)
		if !ok {
			return
		}
		tail := strings.TrimPrefix(c.Request.URL.EscapedPath(), savedClosedThreadsPath+"/")
		_, suffix, _ := strings.Cut(tail, "/")
		escapedItem, rawIndex, found := strings.Cut(strings.TrimPrefix(suffix, "items/"), "/images/")
		itemID, itemErr := url.PathUnescape(escapedItem)
		index, indexErr := strconv.ParseUint(rawIndex, 10, 64)
		if !found || itemErr != nil || itemID == "" || !utf8.ValidString(itemID) || indexErr != nil {
			writeSavedThreadsError(c, savedToolImageMissing("no such image"))
			return
		}
		ctx := c.Request.Context()
		profile, err := ownedStateDirectory(ctx, store)
		if err != nil {
			writeSavedThreadsError(c, savedThreadReadError())
			return
		}
		image, err := lookupSavedToolImage(ctx, store, user, profile, id, itemID, index)
		if err != nil {
			writeSavedThreadsError(c, err)
			return
		}
		data, err := readSavedAttachmentFile(profile, id, image.attachment, image.mime, savedToolImageLimit)
		if err != nil {
			writeSavedThreadsError(c, savedToolImageMissing("the image is gone"))
			return
		}
		writeSavedAttachmentBytes(c, data, image.mime)
	}
}

func lookupSavedToolImage(ctx context.Context, store *state.Store, user identity.User,
	profile, id, itemID string, index uint64) (savedToolImageRef, error) {
	var out savedToolImageRef
	tx, err := store.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, savedThreadReadError()
	}
	defer tx.Rollback()
	thread, _, _, err := authorizedSavedThread(ctx, tx, user, id, true)
	if err != nil {
		return out, err
	}
	if thread.Status != "closed" && thread.Status != "dormant" {
		return out, core.Error{Kind: core.NotFound, Detail: "runtime session not found"}
	}
	raw, err := threadhistory.ReadItem(ctx, tx, thread.ID, itemID)
	if errors.Is(err, sql.ErrNoRows) {
		return out, savedToolImageMissing("no such image")
	}
	if err != nil {
		return out, savedThreadReadError()
	}
	var item struct {
		Kind  string            `json:"type"`
		Tool  string            `json:"tool_name"`
		Files []json.RawMessage `json:"image_files"`
	}
	if err := json.Unmarshal(raw, &item); err != nil || item.Kind != "dynamic_tool" ||
		(item.Tool != "view_image" && item.Tool != "image_generation") || index >= uint64(len(item.Files)) {
		return out, savedToolImageMissing("no such image")
	}

	// The retained path is evidence of a reference, not a filesystem selector.
	// Serve only a same-thread attachment with independently saved MIME authority.
	var stored string
	if err := json.Unmarshal(item.Files[index], &stored); err != nil {
		return out, savedToolImageMissing("the image is gone")
	}
	attachment := filepath.Base(stored)
	if !savedAttachmentSegment(thread.ID) || !savedAttachmentSegment(attachment) ||
		stored != filepath.Join(profile, "runtime-attachments", thread.ID, attachment) {
		return out, savedToolImageMissing("the image is gone")
	}
	mime, err := lookupSavedAttachmentMIME(ctx, tx, thread.ID, attachment)
	if err != nil {
		var problem core.Error
		if errors.As(err, &problem) && problem.Kind == core.NotFound {
			return out, savedToolImageMissing("the image is gone")
		}
		return out, err
	}
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return savedToolImageRef{attachment: attachment, mime: mime}, nil
	default:
		return out, savedToolImageMissing("the image is gone")
	}
}

func savedToolImageMissing(detail string) error {
	return core.Error{Kind: core.NotFound, Detail: detail}
}
