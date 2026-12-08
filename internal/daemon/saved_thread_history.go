package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/sourceform"
	"otto/internal/state"
	"otto/internal/threadhistory"

	"github.com/gin-gonic/gin"
)

const savedThreadSelectByID = `SELECT ` + savedThreadColumns + `,` + savedThreadPhase + `,seq_reserved,
	(SELECT role FROM workspace_members WHERE workspace_id = runtime.workspace_id AND user_id = ?)
	FROM agent_runtime_sessions AS runtime WHERE id = ? AND `

const savedClosedThreadByID = savedThreadSelectByID + savedThreadVisible

func savedClosedThreadHandler(store *state.Store, history bool, timeline threadhistory.TimelinePlanner,
	authorize func(*http.Request) (identity.User, error), lifecycle savedThreadLifecycleActions) func(*gin.Context, identity.User) {
	return func(c *gin.Context, user identity.User) {
		r := c.Request
		id, ok := savedThreadPathID(c)
		if !ok {
			return
		}
		var err error
		var options threadhistory.Options
		if history {
			options, err = parseSavedHistoryOptions(r.URL.RawQuery)
			if err != nil {
				httpjson.Text(c.Writer, http.StatusBadRequest, "Failed to deserialize query string: "+err.Error())
				return
			}
		}
		options.PlanOlder = timeline
		reply, err := readSavedThread(r.Context(), store, user, id, history, options, store.IsExistingRelease(), func() error {
			current, err := authorize(r)
			if err == nil && (current.ID != user.ID || current.IsRoot != user.IsRoot) {
				return forbidden("saved thread authority changed")
			}
			return err
		})
		if err != nil {
			writeSavedThreadsError(c, err)
			return
		}
		if thread, ok := reply.(savedClosedThread); ok {
			thread.LifecycleActions = lifecycle
			reply = thread
		}
		writeJSON(c.Writer, r, http.StatusOK, reply)
	}
}

func readSavedClosedThread(ctx context.Context, store *state.Store, user identity.User, id string, history bool,
	options threadhistory.Options) (any, error) {
	return readSavedThread(ctx, store, user, id, history, options, false, nil)
}

func readSavedThread(ctx context.Context, store *state.Store, user identity.User, id string, history bool,
	options threadhistory.Options, includeLinked bool, checkAfterPlan func() error) (any, error) {
	tx, err := store.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, savedThreadReadError()
	}
	defer tx.Rollback()

	thread, reserved, _, err := authorizedSavedThread(ctx, tx, user, id, includeLinked)
	if err != nil {
		return nil, err
	}
	if !history {
		return thread, nil
	}
	sequence := uint64(max(reserved, thread.LastSequence))
	attempted := false
	if thread.Status != "closed" {
		options.PlanOlder = nil
	}
	if planner := options.PlanOlder; planner != nil {
		options.PlanOlder = func(ctx context.Context, wire []byte) (json.RawMessage, error) {
			attempted = true
			// Read has captured owned projection rows and closed its cursor.
			// The worker must never keep the read transaction open.
			if err := tx.Rollback(); err != nil {
				return nil, err
			}
			return planner(ctx, wire)
		}
	}
	replay, err := threadhistory.Read(ctx, tx, thread.ID, sequence, options)
	if err != nil {
		return nil, savedThreadReadError()
	}
	if attempted {
		// IPC can outlive a workspace grant or the retained row's identity.
		// The response may leave only after a separate current-access read.
		if checkAfterPlan != nil {
			if err := checkAfterPlan(); err != nil {
				return nil, err
			}
		}
		current, err := store.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, savedThreadReadError()
		}
		defer current.Rollback()
		latest, latestReserved, _, err := authorizedSavedThread(ctx, current, user, id, includeLinked)
		if err != nil {
			return nil, err
		}
		if latest.WorkspaceID != thread.WorkspaceID || latest.CreatedBy != thread.CreatedBy ||
			latest.Status != "closed" || uint64(max(latestReserved, latest.LastSequence)) != sequence {
			options.PlanOlder = nil
			replay, err = threadhistory.Read(ctx, current, latest.ID, uint64(max(latestReserved, latest.LastSequence)), options)
			if err != nil {
				return nil, savedThreadReadError()
			}
		}
	}
	return replay, nil
}

func savedThreadPathID(c *gin.Context) (string, bool) {
	part, _, _ := strings.Cut(strings.TrimPrefix(c.Request.URL.EscapedPath(), savedClosedThreadsPath+"/"), "/")
	id, err := url.PathUnescape(part)
	if err != nil || !utf8.ValidString(id) {
		httpjson.Text(c.Writer, http.StatusBadRequest, "Invalid URL: Invalid UTF-8 in `id`")
		return "", false
	}
	return id, true
}

func authorizedSavedClosedThread(ctx context.Context, tx *sql.Tx, user identity.User, id string) (savedClosedThread, int64, auth.Role, error) {
	return authorizedSavedThread(ctx, tx, user, id, false)
}

func authorizedSavedThread(ctx context.Context, tx *sql.Tx, user identity.User, id string, includeLinked bool) (savedClosedThread, int64, auth.Role, error) {
	query := savedClosedThreadByID
	if includeLinked {
		query = savedReadableThreadByID
	}
	return authorizedSavedThreadQuery(ctx, tx, user, id, query)
}

func authorizedSavedThreadQuery(ctx context.Context, tx *sql.Tx, user identity.User, id, query string) (savedClosedThread, int64, auth.Role, error) {
	var reserved int64
	var member *string
	thread, valid, err := scanSavedClosedThread(tx.QueryRowContext(ctx, query, user.ID, id), &reserved, &member)
	if errors.Is(err, sql.ErrNoRows) {
		return thread, 0, "", core.Error{Kind: core.NotFound, Detail: "runtime session not found"}
	}
	if err != nil {
		return thread, 0, "", savedThreadReadError()
	}

	role := savedThreadWorkspaceRole(user, thread.WorkspaceID, member)
	if role == "" {
		return thread, 0, "", forbidden("not a member of this workspace")
	}
	if thread.CreatedBy != user.ID && role != auth.Admin {
		return thread, 0, "", forbidden("not the session owner or a workspace admin")
	}
	if !valid {
		return thread, 0, "", savedThreadReadError()
	}
	return thread, reserved, role, nil
}

func savedThreadReadError() error {
	return core.Error{Kind: core.Internal, Detail: "read saved closed thread"}
}

func parseSavedHistoryOptions(raw string) (threadhistory.Options, error) {
	var opts threadhistory.Options
	seen := make(map[string]bool, 6)
	for _, pair := range sourceform.Pairs(raw) {
		switch pair.Key {
		case "after_sequence", "tail_turns", "before_turn_ordinal", "limit_turns", "max_lines", "compact":
		default:
			continue
		}
		if seen[pair.Key] {
			return opts, fmt.Errorf("duplicate field `%s`", pair.Key)
		}
		seen[pair.Key] = true
		if pair.Key == "compact" {
			opts.Compact = pair.Value == "1" || strings.EqualFold(pair.Value, "true")
			continue
		}
		bits := 64
		if pair.Key == "before_turn_ordinal" {
			bits = 32
		}
		value, err := strconv.ParseUint(strings.TrimPrefix(pair.Value, "+"), 10, bits)
		if err != nil {
			return opts, fmt.Errorf("%s: invalid unsigned integer", pair.Key)
		}
		switch pair.Key {
		case "after_sequence":
			opts.After = value
		case "tail_turns":
			opts.TailTurns = &value
		case "before_turn_ordinal":
			before := uint32(value)
			opts.BeforeTurn = &before
		case "limit_turns":
			opts.LimitTurns = &value
		case "max_lines":
			opts.MaxLines = &value
		}
	}
	return opts, nil
}
