package dbviewer

import (
	"context"
	"fmt"
	"time"

	"otto/internal/core"
	"otto/internal/orchestrator"
)

// AgentSQLDrafter is the concrete source one-shot orchestrator adapter. The
// verified query/EXPLAIN/retry policy remains in the independent NL service.
type AgentSQLDrafter struct {
	orchestrator *orchestrator.Orchestrator
	cwd          string
}

func NewAgentSQLDrafter(agent *orchestrator.Orchestrator, cwd string) (*AgentSQLDrafter, error) {
	if agent == nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "SQL drafting requires real orchestrator"}
	}
	return &AgentSQLDrafter{orchestrator: agent, cwd: cwd}, nil
}

func sqlDraftPrompt(request DraftContext) string {
	dialect := string(request.Engine)
	switch dialect {
	case "mysql":
		dialect = "MySQL"
	case "clickhouse":
		dialect = "ClickHouse SQL"
	case "mongodb":
		dialect = "a MongoDB shell expression (db.coll.find/aggregate)"
	}
	prompt := fmt.Sprintf("You are a %s query author. Output ONLY the query, no prose. It MUST be a read (SELECT / find / aggregate) — never INSERT/UPDATE/DELETE/DROP/DDL. Use ONLY tables and columns from this schema:\n%s\n\nQuestion: %s", dialect, request.SchemaSummary, request.Question)
	if request.Prior != nil {
		prompt += fmt.Sprintf("\nYour previous attempt failed. Fix it.\nPrevious query:\n%s\nEngine error:\n%s\n", request.Prior.SQL, request.Prior.Error)
	}
	return prompt
}
func (d *AgentSQLDrafter) Draft(ctx context.Context, request DraftContext) (string, error) {
	return d.orchestrator.RunAgent(ctx, sqlDraftPrompt(request), d.cwd, nil, 150*time.Second)
}

var _ SQLDrafter = (*AgentSQLDrafter)(nil)
