package daemon

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/state"
	"otto/internal/threadhistory"

	"github.com/gin-gonic/gin"
)

func savedClosedItemHandler(store *state.Store) func(*gin.Context, identity.User) {
	return func(c *gin.Context, user identity.User) {
		id, ok := savedThreadPathID(c)
		if !ok {
			return
		}
		tail := strings.TrimPrefix(c.Request.URL.EscapedPath(), savedClosedThreadsPath+"/")
		_, suffix, _ := strings.Cut(tail, "/")
		itemID, err := url.PathUnescape(strings.TrimPrefix(suffix, "items/"))
		if err != nil || !utf8.ValidString(itemID) {
			httpjson.Text(c.Writer, http.StatusBadRequest, "Invalid URL: Invalid UTF-8 in `item_id`")
			return
		}
		ctx := c.Request.Context()
		tx, err := store.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			writeSavedThreadsError(c, savedThreadReadError())
			return
		}
		defer tx.Rollback()
		thread, _, _, err := authorizedSavedThread(ctx, tx, user, id, store.IsExistingRelease())
		if err != nil {
			writeSavedThreadsError(c, err)
			return
		}
		if thread.Status != "closed" && thread.Status != "dormant" {
			writeSavedThreadsError(c, core.Error{Kind: core.NotFound, Detail: "runtime session not found"})
			return
		}
		row, err := threadhistory.ReadItem(ctx, tx, thread.ID, itemID)
		if errors.Is(err, sql.ErrNoRows) {
			writeSavedThreadsError(c, core.Error{Kind: core.NotFound, Detail: "turn item '" + itemID + "' not found"})
			return
		}
		if err != nil || !utf8.Valid(row) {
			writeSavedThreadsError(c, savedThreadReadError())
			return
		}

		c.Header("Content-Type", "application/json")
		c.Header("Content-Length", strconv.Itoa(len(row)))
		c.Status(http.StatusOK)
		if c.Request.Method != http.MethodHead {
			_, _ = c.Writer.Write(row)
		}
	}
}
