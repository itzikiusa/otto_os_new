package daemon

import (
	"context"
	"database/sql"
	"net/http"

	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/mcp/caller"
	"otto/internal/state"

	"github.com/gin-gonic/gin"
)

// A release-owned family makes its persisted relatives readable. A prior
// release's open row has no Go continuation marker and is read as dormant.
// Keep this read-only exception out of global inventory and write admission.
const savedReadableThreadByID = savedThreadSelectByID + `(` + savedThreadVisible + ` OR EXISTS (
	SELECT 1 FROM agent_runtime_sessions AS family
	WHERE ((family.id = COALESCE(runtime.parent_id, runtime.id) AND family.parent_id IS NULL)
	       OR family.parent_id = COALESCE(runtime.parent_id, runtime.id))
	  AND family.workspace_id = runtime.workspace_id AND family.created_by = runtime.created_by
	  AND (family.closed <> 0 OR EXISTS (SELECT 1 FROM agent_runtime_entities
	       WHERE session_id = family.id AND kind = '` + continuationControlKind + `' AND entity_id = 'control'))))`

const savedThreadPeersSelect = `SELECT ` + savedThreadColumns + `,` + savedThreadPhase + `
	FROM agent_runtime_sessions AS runtime
	WHERE ((id = ? AND parent_id IS NULL) OR parent_id = ?)
	  AND workspace_id = ? AND created_by = ? AND closed = 0
	ORDER BY last_active_at DESC`

type savedThreadPeer struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	IsSelf   bool   `json:"is_self"`
}

func savedThreadPeersHandler(store *state.Store, authorize func(*http.Request) (auth.Context, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		r := c.Request
		credential, err := authorize(r)
		if err != nil {
			writeSavedThreadsError(c, err)
			return
		}
		id, ok := savedThreadPathID(c)
		if !ok {
			return
		}
		ownAgent := credential.ManagedSessionID != nil && *credential.ManagedSessionID == id && !credential.IsScoped()
		if !ownAgent && !caller.IsHuman(credential) {
			writeSavedThreadsError(c, forbidden("a person signed in to Otto must do this — an agent session's, MCP or share credential cannot"))
			return
		}
		peers, err := readSavedThreadPeers(r.Context(), store, credential.EffectiveUser, id)
		if err != nil {
			writeSavedThreadsError(c, err)
			return
		}
		writeJSON(c.Writer, r, http.StatusOK, peers)
	}
}

func readSavedThreadPeers(ctx context.Context, store *state.Store, user identity.User, id string) ([]savedThreadPeer, error) {
	tx, err := store.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, savedThreadReadError()
	}
	defer tx.Rollback()
	anchor, _, role, err := authorizedSavedThread(ctx, tx, user, id, true)
	if err != nil {
		return nil, err
	}
	if role != auth.Editor && role != auth.Admin {
		return nil, forbidden("requires at least editor role in this workspace")
	}
	root := anchor.ID
	if anchor.ParentID != nil {
		root = *anchor.ParentID
	}
	rows, err := tx.QueryContext(ctx, savedThreadPeersSelect, root, root, anchor.WorkspaceID, anchor.CreatedBy)
	if err != nil {
		return nil, savedThreadReadError()
	}
	defer rows.Close()
	peers := make([]savedThreadPeer, 0)
	for rows.Next() {
		thread, valid, err := scanSavedClosedThread(rows)
		if err != nil {
			return nil, savedThreadReadError()
		}
		if valid {
			peers = append(peers, savedThreadPeer{
				ID: thread.ID, Provider: thread.Provider, Title: thread.Title, Status: thread.Status, IsSelf: thread.ID == id,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, savedThreadReadError()
	}
	return peers, nil
}
