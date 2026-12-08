package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

// ParseDatabaseNodeRequest follows nodes/db_query.rs's Value access rather
// than decoding an HTTP QueryRequest. In particular no graph parameter can
// enable confirm_write, read_only, explain, params or a timeout override.
func ParseDatabaseNodeRequest(params json.RawMessage) (string, model.QueryRequest, error) {
	fields := bindingFields(params)
	connection, ok := stringSpec(fields, "connection_id")
	if !ok {
		return "", model.QueryRequest{}, invalid("db_query: missing connection_id")
	}
	statement, ok := stringSpec(fields, "statement")
	if !ok {
		return "", model.QueryRequest{}, invalid("db_query: missing statement")
	}
	rows := unsignedParam(params, "max_rows", 100)
	return connection, model.QueryRequest{Statement: statement, MaxRows: &rows, ConfirmWrite: false}, nil
}
func databaseNodeReply(result model.QueryResult) (json.RawMessage, []string) {
	return encodeRaw(struct {
		Columns      []model.Column `json:"columns"`
		Rows         [][]any        `json:"rows"`
		RowsReturned int            `json:"rows_returned"`
		Truncated    bool           `json:"truncated"`
	}{result.Columns, result.Rows, len(result.Rows), result.Truncated}), []string{fmt.Sprintf("db_query: %d rows returned", len(result.Rows))}
}
func (s *Service) executeDatabaseQuery(ctx context.Context, runID string, node Node) (json.RawMessage, []string, error) {
	if s.o.Database == nil {
		return nil, nil, invalid("unsupported workflow node kind in pure driver: db_query (actual database service unavailable)")
	}
	connection, req, e := ParseDatabaseNodeRequest(node.Params)
	if e != nil {
		return nil, nil, e
	}
	run, e := s.o.Store.GetRun(ctx, runID)
	if e != nil {
		return nil, nil, e
	}
	wf, e := s.o.Store.DefinitionForRun(ctx, run)
	if e != nil {
		return nil, nil, e
	}
	user := s.agentActor(ctx, run, wf)
	result, e := s.o.Database.Run(ctx, connection, user.ID, req)
	if e != nil {
		return nil, nil, core.Error{Kind: core.Upstream, Detail: "db_query: " + e.Error()}
	}
	raw, logs := databaseNodeReply(result)
	return raw, logs, nil
}
