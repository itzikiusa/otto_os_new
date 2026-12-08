package dbviewer

import (
	"context"
	"fmt"
	"sync"

	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

// assistEntry is daemon-owned ephemeral state. The key is never persisted to
// database history, API responses or events; only the owned q script contains it.
type assistEntry struct {
	dir, key, sessionID, connectionID, workspaceID, provider, userID string
	node                                                             *string
}

type AssistRegistry struct {
	db      *Service
	mu      sync.Mutex
	entries map[string]assistEntry
	pending map[string]*assistPendingOwner
}

func NewAssistRegistry(db *Service) (*AssistRegistry, error) {
	if db == nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "DB assistant requires database service"}
	}
	return &AssistRegistry{db: db, entries: map[string]assistEntry{}}, nil
}

func (r *AssistRegistry) lookup(id string) (assistEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[id]
	if entry.node != nil {
		value := *entry.node
		entry.node = &value
	}
	return entry, ok
}

type AssistQueryResult struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
	Error   *string  `json:"error,omitempty"`
}

// QueryTool preserves the source public assist-key route's narrow classifier
// plus ordinary guarded Run. It does not substitute the distinct MCP route.
func (r *AssistRegistry) QueryTool(ctx context.Context, id, key, statement string) (AssistQueryResult, error) {
	result := AssistQueryResult{Columns: []string{}, Rows: [][]any{}}
	entry, ok := r.lookup(id)
	if !ok {
		return result, core.Error{Kind: core.NotFound, Detail: "db assist " + id}
	}
	if key == "" || key != entry.key {
		return result, core.Error{Kind: core.Unauthorized}
	}
	connection, e := r.db.GetConnection(ctx, entry.connectionID)
	if e != nil {
		return result, e
	}
	engine, browsable := engineForKind(connection.Kind)
	if !browsable {
		message := fmt.Sprintf("%s is not a browsable database", connection.Name)
		result.Error = &message
		return result, nil
	}
	if r.db.StatementIsWrite(ctx, engine, statement) {
		message := "read-only: writes/DDL are not allowed from the DB Assistant"
		result.Error = &message
		return result, nil
	}
	cap := uint64(200)
	query, e := r.db.Run(ctx, entry.connectionID, entry.userID, model.QueryRequest{Statement: statement, Node: entry.node, MaxRows: &cap})
	if e != nil {
		message := e.Error()
		result.Error = &message
		return result, nil
	}
	for _, column := range query.Columns {
		result.Columns = append(result.Columns, column.Name)
	}
	result.Rows = query.Rows
	return result, nil
}
