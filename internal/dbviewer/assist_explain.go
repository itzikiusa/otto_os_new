package dbviewer

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/resourceaccess"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
)

type ExplainRequest struct {
	Content     string  `json:"content"`
	Question    *string `json:"question"`
	Title       *string `json:"title"`
	WorkspaceID *string `json:"workspace_id"`
}

const explainDefaultQuestion = "Explain this database schema/result: describe each table/field, the relationships, and anything notable (indexing, normalization, possible issues). Then suggest a few useful queries."

// Explain is the source create-and-delayed-input route, separate from a managed
// assistant turn. It returns the real live session before sending the prompt.
func (a *Assistant) Explain(ctx context.Context, connection string, user identity.User, bearer string, req ExplainRequest) (sessionmodel.Session, error) {
	ctx, release, e := a.registry.db.AdmitOperation(ctx)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	defer release()
	if e = a.grants.CheckGlobal(ctx, user, access.Agents, access.Edit, "Database explanations require permission to run host agents"); e != nil {
		return sessionmodel.Session{}, e
	}
	conn, e := a.registry.db.GetConnection(ctx, connection)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	workspace := conn.WorkspaceID
	if workspace == nil {
		workspace = req.WorkspaceID
	}
	if workspace == nil {
		return sessionmodel.Session{}, core.Error{Kind: core.Invalid, Detail: "a workspace_id is required"}
	}
	if e = a.roles.Check(ctx, user, *workspace, auth.Editor); e != nil {
		return sessionmodel.Session{}, e
	}
	ws, e := a.workspaces.Get(ctx, *workspace)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	// This older source route intentionally uses the legacy string resolver,
	// ignores failed global preference reads, and does not skip disabled defaults.
	global, _ := a.o.Providers.GlobalDefaultProvider(ctx)
	provider := meta.ResolveProvider([]string{meta.WorkspaceDefault(ws.Settings), global})
	_ = a.trust.Ensure(provider, ws.RootPath)
	question := explainDefaultQuestion
	if req.Question != nil && strings.TrimSpace(*req.Question) != "" {
		question = *req.Question
	}
	prompt := fmt.Sprintf("You are a database expert. A user is exploring the `%s` (%s) connection in Otto.\n\n%s\n\n--- DATABASE CONTEXT ---\n%s\n", conn.Name, conn.Kind, question, req.Content)
	title := "Explain " + conn.Name
	if req.Title != nil {
		title = *req.Title
	}
	if e = access.NewResourceAccess(a.registry.db.pool).Check(ctx, user, access.ResourceRef{Kind: access.Connection, ID: connection}, "db_query"); e != nil {
		return sessionmodel.Session{}, e
	}
	row, e := a.o.Manager.Create(ctx, ws, user.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title, CWD: &ws.RootPath, Meta: assistExplainMeta(connection)}, nil)
	if e != nil {
		return sessionmodel.Session{}, e
	}
	owned, finish, e := a.registry.db.AdmitOperation(auth.CarryRequestCredential(ctx, context.Background()))
	if e != nil {
		return sessionmodel.Session{}, e
	}
	go func() {
		defer finish()
		timer := time.NewTimer(1500 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-owned.Done():
			return
		case <-timer.C:
		}
		if e := a.delayedExplainInput(owned, user.ID, row.ID, bearer, prompt); e != nil {
			slog.Warn("delayed session input denied or failed", "session", row.ID, "error", e)
		}
	}()
	return row, nil
}

func assistExplainMeta(connection string) []byte {
	raw, _ := json.Marshal(map[string]string{"source": "db_assist", "connection_id": connection})
	return raw
}

func (a *Assistant) delayedExplainInput(ctx context.Context, user, id, bearer, prompt string) error {
	pool := a.registry.db.pool
	actor, e := auth.New(pool).Authenticate(ctx, bearer)
	if e != nil {
		return e
	}
	if actor.EffectiveUser.ID != user || actor.MCPOnly || actor.Scope != nil {
		return core.Error{Kind: core.Unauthorized}
	}
	row, e := a.o.Manager.Get(ctx, id)
	if e != nil {
		return e
	}
	current, e := identity.New(pool).Get(ctx, user)
	if e != nil {
		return e
	}
	if current.Disabled {
		return core.Error{Kind: core.Forbidden, Detail: "account disabled"}
	}
	role, e := a.roles.RoleOf(ctx, current, row.WorkspaceID)
	if e != nil {
		return e
	}
	if role == nil || (*role != auth.Editor && *role != auth.Admin) {
		return core.Error{Kind: core.Forbidden, Detail: "workspace Editor access is required for session input"}
	}
	if !current.IsRoot && current.ID != row.CreatedBy && *role != auth.Admin {
		return core.Error{Kind: core.Forbidden, Detail: "not the session owner or a workspace admin"}
	}
	if e = resourceaccess.New(pool).Check(ctx, current, row); e != nil {
		return e
	}
	return a.o.Manager.HumanInput(ctx, id, user, false, true, []byte(prompt+"\n"))
}
