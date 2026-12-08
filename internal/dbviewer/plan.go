package dbviewer

import (
	"bytes"
	"context"
	"encoding/json"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"strings"
)

func (s *Service) QueryPlan(ctx context.Context, id, user, statement string, node *string) (model.DBQueryPlan, error) {
	node = canonicalNode(node)
	r, e := s.resolve(ctx, id, user, accessChild(node), "db_query", false)
	if e != nil {
		return model.DBQueryPlan{}, e
	}
	defer r.release()
	snap, e := s.accessSnapshot(ctx, id)
	if e != nil {
		return model.DBQueryPlan{}, e
	}
	if e = s.executionAccessSnapshot(ctx, snap, user, model.QueryRequest{Statement: statement, Node: node}); e != nil {
		return model.DBQueryPlan{}, e
	}
	if e = s.access.verifyNative(ctx, snap.connection, snap.policy, user, r.profileID, r.driver, r.config); e != nil {
		return model.DBQueryPlan{}, e
	}
	result, e := model.RunWithLifecycle(ctx, r.config, func(run context.Context) (model.DBQueryPlan, error) {
		return r.driver.QueryPlan(run, r.config, statement, node)
	})
	if e != nil {
		return model.DBQueryPlan{}, e
	}
	if e = s.Authorize(ctx, id, user, node, "db_query"); e != nil {
		return model.DBQueryPlan{}, e
	}
	return result, nil
}
func (s *Service) ExplainValidate(ctx context.Context, id, user string, node *string, sql string) (string, error) {
	c, e := s.connections.Get(ctx, id)
	if e != nil {
		return "", e
	}
	engine, ok := engineForKind(c.Kind)
	if !ok {
		return "", core.Error{Kind: core.Invalid, Detail: "connection is not a browsable database"}
	}
	request := model.QueryRequest{Node: node}
	switch engine {
	case model.Mysql, model.Postgres, model.Clickhouse:
		request.Statement = "EXPLAIN " + sql
	case model.Mongodb:
		request.Statement = sql
		request.Explain = true
	case model.Redis:
		return "", core.Error{Kind: core.Invalid, Detail: "EXPLAIN is not supported for Redis"}
	}
	result, e := s.Run(ctx, id, user, request)
	if e != nil {
		return "", e
	}
	return renderPlanText(result), nil
}
func renderPlanText(result model.QueryResult) string {
	var out strings.Builder
	for _, row := range result.Rows {
		cells := make([]string, len(row))
		for i, cell := range row {
			if text, ok := cell.(string); ok {
				cells[i] = text
			} else {
				var encoded bytes.Buffer
				encoder := json.NewEncoder(&encoded)
				encoder.SetEscapeHTML(false)
				_ = encoder.Encode(cell)
				cells[i] = strings.TrimSuffix(encoded.String(), "\n")
			}
		}
		out.WriteString(strings.Join(cells, " | "))
		out.WriteByte('\n')
	}
	if out.Len() == 0 {
		return "(empty plan)"
	}
	return out.String()
}
