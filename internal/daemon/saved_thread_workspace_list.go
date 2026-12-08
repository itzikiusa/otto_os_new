package daemon

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/sourceform"
	"otto/internal/state"

	"github.com/gin-gonic/gin"
)

func savedWorkspaceThreadsHandler(store *state.Store, structuredStorage bool, lifecycle savedThreadLifecycleActions) func(*gin.Context, identity.User) {
	return func(c *gin.Context, user identity.User) {
		r := c.Request
		raw, _, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/api/v1/workspaces/"), "/")
		workspace, err := url.PathUnescape(raw)
		if err != nil || !utf8.ValidString(workspace) {
			httpjson.Text(c.Writer, http.StatusBadRequest, "Invalid URL: Invalid UTF-8 in `id`")
			return
		}
		filter, err := parseSavedWorkspaceThreadFilter(r.URL.RawQuery)
		if err != nil {
			httpjson.Text(c.Writer, http.StatusBadRequest, "Failed to deserialize query string: "+err.Error())
			return
		}
		rows, err := listSavedWorkspaceThreads(r.Context(), store, user, workspace, filter, structuredStorage)
		if err != nil {
			writeSavedThreadsError(c, err)
			return
		}
		writeSavedThreadList(c, rows, lifecycle)
	}
}

type savedWorkspaceThreadFilter struct {
	Source, Origin string
}

func parseSavedWorkspaceThreadFilter(query string) (savedWorkspaceThreadFilter, error) {
	var filter savedWorkspaceThreadFilter
	seen := make(map[string]bool, 2)
	for _, pair := range sourceform.Pairs(query) {
		switch pair.Key {
		case "source":
			filter.Source = pair.Value
		case "origin_id":
			filter.Origin = pair.Value
		default:
			continue
		}
		if seen[pair.Key] {
			return savedWorkspaceThreadFilter{}, fmt.Errorf("duplicate field `%s`", pair.Key)
		}
		seen[pair.Key] = true
	}
	return filter, nil
}

func listSavedWorkspaceThreads(ctx context.Context, store *state.Store, user identity.User, workspace string,
	filter savedWorkspaceThreadFilter, structuredStorage bool) ([]savedClosedThread, error) {
	tx, err := store.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, savedThreadReadError()
	}
	defer tx.Rollback()

	// Scope and the optional adopted inventory are read from one snapshot.
	var member *string
	if !user.IsRoot && workspace != "scratch" {
		err := tx.QueryRowContext(ctx, `SELECT (SELECT role FROM workspace_members WHERE workspace_id=? AND user_id=?)`,
			workspace, user.ID).Scan(&member)
		if err != nil {
			return nil, savedThreadReadError()
		}
	}
	role := savedThreadWorkspaceRole(user, workspace, member)
	if role == "" {
		return nil, forbidden("not a member of this workspace")
	}
	if !structuredStorage {
		return []savedClosedThread{}, nil
	}

	query := savedClosedThreadsSelect
	if filter.Source != "" || filter.Origin != "" {
		query = savedThreadsSelect
	}
	query += " AND workspace_id = ?"
	args := []any{workspace}
	if role != auth.Admin {
		query += " AND created_by = ?"
		args = append(args, user.ID)
	}
	const plainMeta = "CASE WHEN json_valid(meta) THEN meta END"
	if filter.Source != "" {
		query += " AND json_extract(" + plainMeta + ", '$.source') = ?"
		args = append(args, filter.Source)
	}
	if filter.Origin != "" {
		query += " AND json_extract(" + plainMeta + ", '$.origin.id') = ?"
		args = append(args, filter.Origin)
	}
	rows, err := querySavedThreadList(ctx, tx, query, args...)
	if err != nil {
		return nil, savedThreadReadError()
	}
	return rows, nil
}

func savedThreadWorkspaceRole(user identity.User, workspace string, member *string) auth.Role {
	switch {
	case user.IsRoot:
		return auth.Admin
	case workspace == "scratch":
		return auth.Editor
	case member != nil:
		switch role := auth.Role(*member); role {
		case auth.Viewer, auth.Editor, auth.Admin:
			return role
		}
	}
	return ""
}
