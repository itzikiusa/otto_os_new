package dbviewer

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/skillinline"
	"otto/internal/workspaces"
)

type AssistantOptions struct {
	Registry      *AssistRegistry
	Manager       *sessionmanager.Manager
	Turns         *agentrun.Service
	Providers     *providerresolve.Resolver
	Skills        *skillinline.Resolver
	Events        *events.Bus
	DataDir, Home string
	Port          uint16
}
type Assistant struct {
	registry   *AssistRegistry
	o          AssistantOptions
	roles      *access.RoleChecker
	grants     *access.GrantsRepo
	workspaces *workspaces.Repo
	trust      *sessionmanager.TrustStore
}

func NewAssistant(o AssistantOptions) (*Assistant, error) {
	if o.Registry == nil || o.Registry.db == nil || o.Manager == nil || o.Turns == nil || o.Providers == nil || o.Skills == nil || o.Events == nil || !filepath.IsAbs(o.DataDir) || !filepath.IsAbs(o.Home) || o.Port == 0 {
		return nil, core.Error{Kind: core.Invalid, Detail: "DB assistant requires concrete managed-turn, provider, skill, event and owned-directory dependencies"}
	}
	pool := o.Registry.db.pool
	return &Assistant{registry: o.Registry, o: o, roles: access.NewRoleChecker(pool), grants: access.NewGrantsRepo(pool), workspaces: workspaces.New(pool), trust: sessionmanager.NewTrustStore(o.Home)}, nil
}

type AssistRequest struct {
	Question        string  `json:"question"`
	Mode            *string `json:"mode"`
	Node            *string `json:"node"`
	Provider        *string `json:"provider"`
	ResultContext   *string `json:"result_context"`
	AssistID        *string `json:"assist_id"`
	WorkspaceID     *string `json:"workspace_id"`
	ClientRequestID *string `json:"client_request_id"`
}
type AssistResponse struct {
	AssistID        string `json:"assist_id"`
	SessionID       string `json:"session_id"`
	SQL             string `json:"sql"`
	Note            string `json:"note"`
	ClientRequestID string `json:"client_request_id,omitempty"`
}
type AssistSummary struct {
	Markdown string `json:"markdown"`
}

func (a *Assistant) requireAgent(ctx context.Context, user identity.User, workspace string) error {
	if e := a.roles.Check(ctx, user, workspace, auth.Editor); e != nil {
		return e
	}
	return a.grants.CheckGlobal(ctx, user, access.Agents, access.Edit, "DB Assistant requires permission to run host agents")
}
func (a *Assistant) requireSession(ctx context.Context, user identity.User, id string) error {
	session, e := a.o.Manager.Get(ctx, id)
	if e != nil {
		return e
	}
	if !access.SessionOwnerOrAdmin(ctx, a.roles, user, session.WorkspaceID, session.CreatedBy) {
		return core.Error{Kind: core.Forbidden, Detail: "not the owner of this session"}
	}
	return nil
}
func assistMeta(id, connection string, node *string) json.RawMessage {
	raw, _ := json.Marshal(map[string]any{"source": "db_assist", "assist_id": id, "connection_id": connection, "resource_node": node})
	return raw
}
func assistRead(path string) string {
	raw, e := os.ReadFile(path)
	if e != nil || !utf8.Valid(raw) {
		return ""
	}
	return strings.TrimSpace(string(raw))
}
func assistRequestCorrelation(value *string) (string, error) {
	if value == nil {
		return "", nil
	}
	if len(*value) > 128 {
		return "", core.Error{Kind: core.Invalid, Detail: "client_request_id must be at most 128 UTF-8 bytes"}
	}
	return *value, nil
}

func (a *Assistant) publish(entry assistEntry, id, sql, note, clientRequestID string) {
	_, _ = a.o.Events.Publish(events.DbAssistUpdated{WorkspaceID: entry.workspaceID, ConnectionID: entry.connectionID, AssistID: id, SQL: sql, Note: note, ClientRequestID: clientRequestID})
}
func (a *Assistant) pollAnswer(ctx context.Context, entry assistEntry, id, clientRequestID string) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(900 * time.Millisecond)
		defer ticker.Stop()
		last := ""
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sql := assistRead(filepath.Join(entry.dir, "ANSWER.sql"))
				if sql != "" && sql != last {
					last = sql
					a.publish(entry, id, sql, assistRead(filepath.Join(entry.dir, "NOTE.txt")), clientRequestID)
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}

func (a *Assistant) Turn(ctx context.Context, connection string, user identity.User, req AssistRequest) (AssistResponse, error) {
	// Capture per-turn metadata before admission, files or agent work. Never persist it in the assist registry.
	clientRequestID, e := assistRequestCorrelation(req.ClientRequestID)
	if e != nil {
		return AssistResponse{}, e
	}
	ctx, release, e := a.registry.db.AdmitOperation(ctx)
	if e != nil {
		return AssistResponse{}, e
	}
	defer release()
	conn, e := a.registry.db.GetConnection(ctx, connection)
	if e != nil {
		return AssistResponse{}, e
	}
	workspace := conn.WorkspaceID
	if workspace == nil {
		workspace = req.WorkspaceID
	}
	if workspace == nil {
		return AssistResponse{}, core.Error{Kind: core.Invalid, Detail: "a workspace_id is required"}
	}
	if e = a.requireAgent(ctx, user, *workspace); e != nil {
		return AssistResponse{}, e
	}
	ws, e := a.workspaces.Get(ctx, *workspace)
	if e != nil {
		return AssistResponse{}, e
	}
	engine, ok := engineForKind(conn.Kind)
	if !ok {
		return AssistResponse{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("%s is not a browsable database", conn.Name)}
	}
	entry, resumed := assistEntry{}, false
	if req.AssistID != nil {
		entry, resumed = a.registry.lookup(*req.AssistID)
	}
	id := core.NewID()
	if resumed {
		if entry.userID != user.ID || entry.connectionID != connection || entry.workspaceID != *workspace || req.Node != nil && (entry.node == nil || *req.Node != *entry.node) {
			return AssistResponse{}, core.Error{Kind: core.NotFound, Detail: "DB assistant"}
		}
		if e = a.requireSession(ctx, user, entry.sessionID); e != nil {
			return AssistResponse{}, e
		}
		id = *req.AssistID
	} else {
		entry = assistEntry{dir: filepath.Join(a.o.DataDir, "db_assist", id), key: core.NewID(), connectionID: connection, workspaceID: *workspace, userID: user.ID, provider: a.o.Providers.ResolveOrFallback(ctx, &ws, req.Provider, "db_assist")}
	}
	if req.Node != nil {
		value := *req.Node
		entry.node = &value
	}
	if e = a.registry.db.Authorize(ctx, connection, user.ID, entry.node, "db_query"); e != nil {
		return AssistResponse{}, e
	}
	turnCtx, cancelTurn := context.WithCancel(ctx)
	pending, e := a.registry.beginAssistTurn(id, entry, resumed, cancelTurn)
	if e != nil {
		cancelTurn()
		return AssistResponse{}, e
	}
	defer a.registry.finishAssistTurn(id, pending)
	defer cancelTurn()
	ctx = turnCtx
	mode := ""
	if req.Mode != nil {
		mode = *req.Mode
	}
	mode = NormalizeAssistMode(mode)
	if e = os.MkdirAll(entry.dir, 0755); e != nil {
		return AssistResponse{}, core.Error{Kind: core.Internal, Detail: "db_assist dir: " + e.Error()}
	}
	schema, e := a.registry.db.SchemaContext(ctx, connection, user.ID, entry.node)
	if e != nil {
		schema = fmt.Sprintf("(schema unavailable — use ./q to introspect: %v)", e)
	}
	active := AssistNodeLabel(entry.node)
	_ = os.WriteFile(filepath.Join(entry.dir, "SCHEMA.md"), []byte(schema), 0666)
	_ = os.WriteFile(filepath.Join(entry.dir, "CONTEXT.md"), []byte(BuildAssistContext(conn.Name, string(engine), active, req.Question, mode)), 0666)
	if mode == "investigate" && req.ResultContext != nil {
		_ = os.WriteFile(filepath.Join(entry.dir, "RESULT.md"), []byte(BuildAssistResult(*req.ResultContext)), 0666)
	}
	qpath := filepath.Join(entry.dir, "q")
	_ = os.WriteFile(qpath, []byte(BuildAssistQScript(a.o.Port, id, entry.key)), 0666)
	_ = os.Chmod(qpath, 0755)
	_ = a.trust.Ensure(entry.provider, entry.dir)
	stop := a.pollAnswer(ctx, entry, id, clientRequestID)
	defer stop()
	prompt := skillinline.Compose(a.o.Skills.Resolve("db-"+string(engine)), BuildAssistPrompt(conn.Name, string(engine), active, req.Question, mode))
	var sid *string
	if resumed {
		sid = &entry.sessionID
	}
	turn, e := a.o.Turns.RunOwnedChatTurn(ctx, ws, user, agentrun.TurnRequest{OnStartupAttempt: func() { a.registry.attemptAssistStartup(pending) }, OnRetirement: func(capability *sessionmanager.SessionRetirement) {
		a.registry.captureAssistRetirement(pending, capability)
	}, ExistingSessionID: sid, Title: "DB Assistant: " + conn.Name, CWD: entry.dir, Provider: entry.provider, Meta: assistMeta(id, connection, entry.node), Prompt: prompt, StuckAfter: agentrun.StuckIdle, OnReady: func(sid string) {
		if !a.registry.readyAssistTurn(pending, sid) {
			return
		}
		_, _ = a.o.Events.Publish(events.DbAssistSessionStarted{WorkspaceID: *workspace, ConnectionID: connection, AssistID: id, SessionID: sid, ClientRequestID: clientRequestID})
	}})
	stop()
	if e != nil {
		return AssistResponse{}, e
	}
	sql := assistRead(filepath.Join(entry.dir, "ANSWER.sql"))
	if sql == "" {
		sql, _ = agentrun.ExtractFenced(turn.Reply, "sql")
	}
	note := assistRead(filepath.Join(entry.dir, "NOTE.txt"))
	if note == "" {
		note = AssistFirstLine(turn.Reply)
	}
	entry.sessionID = turn.SessionID
	// Source publishes this registry/key only after the first successful turn.
	if !a.registry.publishAssistTurn(id, pending, entry) {
		return AssistResponse{}, core.Error{Kind: core.Conflict, Detail: "DB assistant closed during turn"}
	}
	a.publish(entry, id, sql, note, clientRequestID)
	return AssistResponse{AssistID: id, SessionID: turn.SessionID, SQL: sql, Note: note, ClientRequestID: clientRequestID}, nil
}

func (a *Assistant) owned(connection, id string, user identity.User) (assistEntry, error) {
	entry, ok := a.registry.lookup(id)
	if !ok || entry.connectionID != connection || entry.userID != user.ID {
		return assistEntry{}, core.Error{Kind: core.NotFound, Detail: "db assist " + id}
	}
	return entry, nil
}
func (a *Assistant) Summary(ctx context.Context, connection, id string, user identity.User) (AssistSummary, error) {
	ctx, release, e := a.registry.db.AdmitOperation(ctx)
	if e != nil {
		return AssistSummary{}, e
	}
	defer release()
	entry, e := a.owned(connection, id, user)
	if e != nil {
		return AssistSummary{}, e
	}
	if e = a.requireAgent(ctx, user, entry.workspaceID); e != nil {
		return AssistSummary{}, e
	}
	if e = a.registry.db.Authorize(ctx, connection, user.ID, entry.node, "db_query"); e != nil {
		return AssistSummary{}, e
	}
	if e = a.requireSession(ctx, user, entry.sessionID); e != nil {
		return AssistSummary{}, e
	}
	ws, e := a.workspaces.Get(ctx, entry.workspaceID)
	if e != nil {
		return AssistSummary{}, e
	}
	turnCtx, cancelTurn := context.WithCancel(ctx)
	pending, e := a.registry.beginAssistTurn(id, entry, true, cancelTurn)
	if e != nil {
		cancelTurn()
		return AssistSummary{}, e
	}
	defer a.registry.finishAssistTurn(id, pending)
	defer cancelTurn()
	ctx = turnCtx
	path := filepath.Join(entry.dir, "SUMMARY.md")
	_ = os.Remove(path)
	turn, e := a.o.Turns.RunOwnedChatTurn(ctx, ws, user, agentrun.TurnRequest{OnStartupAttempt: func() { a.registry.attemptAssistStartup(pending) }, OnRetirement: func(capability *sessionmanager.SessionRetirement) {
		a.registry.captureAssistRetirement(pending, capability)
	}, ExistingSessionID: &entry.sessionID, Title: "DB Assistant: summary", CWD: entry.dir, Provider: entry.provider, Meta: assistMeta(id, connection, entry.node), Prompt: AssistSummaryPrompt(), StuckAfter: agentrun.StuckIdle})
	if e != nil {
		return AssistSummary{}, e
	}
	markdown := assistRead(path)
	if markdown == "" {
		markdown = strings.TrimSpace(turn.Reply)
	}
	return AssistSummary{Markdown: markdown}, nil
}
func (a *Assistant) CloseAssist(ctx context.Context, connection, id string, user identity.User) error {
	owner, e := a.registry.closeAssistOwner(connection, id, user.ID, func(entry assistEntry) error { return a.roles.Check(ctx, user, entry.workspaceID, auth.Editor) })
	if e != nil {
		return e
	}
	if e = owner.join(ctx); e != nil {
		return e
	}
	leases, e := owner.retireSessions(ctx, a.o.Manager)
	if e != nil {
		return e
	}
	defer func() {
		for _, lease := range leases {
			lease.Release()
		}
	}()
	if e = os.RemoveAll(owner.entry.dir); e != nil {
		return e
	}
	a.registry.mu.Lock()
	if a.registry.pending[id] == owner {
		delete(a.registry.pending, id)
	}
	a.registry.mu.Unlock()
	return nil
}
