package dbviewer

import (
	"context"
	"fmt"
	"strings"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/redis"
	"otto/internal/dbdrivers/sqlaccess"
	"otto/internal/redact"
	"otto/internal/sqlast"
)

const WriteBlockedPrefix = "write_blocked: "
const MCPReadOnlyPrefix = "mcp_read_only: "
const ReadOnlyPrefix = "read_only: "
const MCPMaxRows uint64 = 200
const MCPTimeoutMS uint64 = 15000
const agentConfirmRefused = "an agent session's credential cannot confirm a write to a production / read-only connection — a person signed in to Otto must run it"

func MCPQueryTimeoutMS(requested *uint64) uint64 {
	if requested != nil && *requested > 0 && *requested < MCPTimeoutMS {
		return *requested
	}
	return MCPTimeoutMS
}
func EnsureReadOnly(ctx context.Context, p sqlast.Parser, e model.Engine, sql string) error {
	return classifyReadOnly(ctx, p, e, sql, MCPReadOnlyPrefix, "only read-only statements may run over MCP")
}
func EnsureReadOnlyRequest(ctx context.Context, p sqlast.Parser, e model.Engine, sql string) error {
	return classifyReadOnly(ctx, p, e, sql, ReadOnlyPrefix, "this run was requested read-only")
}
func EnsureExportReadOnly(ctx context.Context, p sqlast.Parser, e model.Engine, sql string) error {
	return classifyReadOnly(ctx, p, e, sql, ReadOnlyPrefix, "an export re-runs the statement, so it must be a read")
}
func classifyReadOnly(ctx context.Context, p sqlast.Parser, e model.Engine, sql, prefix, why string) error {
	if strings.TrimSpace(sql) == "" {
		return core.Error{Kind: core.Invalid, Detail: "empty statement"}
	}
	if StatementIsWrite(ctx, p, e, sql) {
		return core.Error{Kind: core.Forbidden, Detail: prefix + why + "; this statement is classified as a write/DDL"}
	}
	if e == model.Redis && redis.StatementUsesKeys(sql) {
		return core.Error{Kind: core.Forbidden, Detail: prefix + "KEYS blocks the Redis server while it scans every key; use SCAN with MATCH and COUNT instead"}
	}
	return nil
}
func maskResult(result *model.QueryResult) {
	for _, row := range result.Rows {
		for i, value := range row {
			row[i] = redact.RedactJSON(value).Value
		}
	}
	result.Masked = true
	for i := range result.MoreResults {
		maskResult(&result.MoreResults[i])
	}
}
func guardSettingHint(c connectionsrepo.Connection) string {
	if c.ReadOnly && c.Environment.IsProduction() {
		return "turn off Read-only and set an environment other than Production"
	}
	if c.ReadOnly {
		return "turn off Read-only"
	}
	return "set an environment other than Production"
}
func engineForKind(kind connectionsrepo.ConnectionKind) (model.Engine, bool) {
	e := model.Engine(kind)
	switch e {
	case model.Mysql, model.Redis, model.Mongodb, model.Clickhouse, model.Postgres:
		return e, true
	}
	return "", false
}
func guardWrite(ctx context.Context, p sqlast.Parser, c connectionsrepo.Connection, req model.QueryRequest) error {
	if req.ConfirmWrite && !auth.RequestIsAgent(ctx) {
		return nil
	}
	if !c.IsWriteGuarded() {
		return nil
	}
	engine, known := engineForKind(c.Kind)
	write := !known || StatementIsWrite(ctx, p, engine, req.Statement)
	keys := known && engine == model.Redis && redis.StatementUsesKeys(req.Statement)
	if !write && !keys {
		return nil
	}
	if req.ConfirmWrite {
		return core.Error{Kind: core.Forbidden, Detail: agentConfirmRefused}
	}
	reason := fmt.Sprintf("read-only connection '%s'", c.Name)
	if c.Environment.IsProduction() {
		reason = fmt.Sprintf("production connection '%s'", c.Name)
	}
	agent := auth.RequestIsAgent(ctx)
	if !write {
		next := "use SCAN with MATCH/COUNT, or confirm to run it"
		if agent {
			next = "use SCAN with MATCH/COUNT instead"
		}
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("%sKEYS blocks the Redis server while it scans every key on this %s; %s", WriteBlockedPrefix, reason, next)}
	}
	if agent {
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("%sthis is a %s, so an agent cannot write to it; a person can run the write in the Database Explorer, or %s in the connection's settings", WriteBlockedPrefix, reason, guardSettingHint(c))}
	}
	return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("%sthis is a %s; confirm the write to run it", WriteBlockedPrefix, reason)}
}
func (s *Service) executionAccessSnapshot(ctx context.Context, snap accessSnapshot, user string, req model.QueryRequest) error {
	if snap.policy.Mode != access.Enforced {
		return nil
	}
	c := snap.connection
	engine, ok := engineForKind(c.Kind)
	if !ok {
		return core.Error{Kind: core.Invalid, Detail: "not a database"}
	}
	operations, e := sqlaccess.Operations(ctx, s.parser, engine, req.Statement, func(engine model.Engine, statement string) bool {
		return StatementIsWrite(ctx, s.parser, engine, statement)
	})
	if e != nil {
		return e
	}
	child := accessChild(req.Node)
	for _, operation := range operations {
		if e = s.access.checkWith(ctx, c, snap.policy, user, child, operation); e != nil {
			return e
		}
	}
	if extra := sqlaccess.UnparsedReadRequires(engine); extra != nil {
		found := false
		for _, op := range operations {
			found = found || op == *extra
		}
		if !found {
			if e = s.access.checkWith(ctx, c, snap.policy, user, child, *extra); e != nil {
				return e
			}
		}
	}
	mutation := false
	for _, operation := range operations {
		mutation = mutation || operation != "db_query"
	}
	if c.ReadOnly && mutation {
		return core.Error{Kind: core.Forbidden, Detail: fmt.Sprintf("read-only connection '%s' cannot perform database mutations; turn off Read-only in the connection's settings to allow them", c.Name)}
	}
	if c.Environment.IsProduction() && mutation {
		return core.Error{Kind: core.Forbidden, Detail: fmt.Sprintf("review_required: on production connection '%s', changes require an approved immutable change — submit one in Database Explorer → Changes, or set an environment other than Production in the connection's settings", c.Name)}
	}
	return nil
}
