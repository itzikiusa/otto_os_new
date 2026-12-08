package mcprepo

import (
	"context"
	"database/sql"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type Registry struct{ store *state.Store }

func NewRegistry(store *state.Store) *Registry { return &Registry{store: store} }

const serverColumns = `id,workspace_id,name,transport,command,args_json,env_json,url,description,headers_json,secret_env_keys,secret_header_keys,secret_ref,injection_risk,managed,default_tool_access,enabled,health_status,health_checked_at,health_latency_ms,health_error,tools_count,tools_discovered_at,created_by,created_at,updated_at`

func readServer(row scanner) (mcp.ServerDetail, error) {
	var v mcp.ServerDetail
	var args, env, headers, envKeys, headerKeys, shared string
	var secret *string
	var managed, enabled, allWorkspaces int64
	err := row.Scan(&v.ID, &v.WorkspaceID, &v.Name, &v.Transport, &v.Command, &args, &env, &v.URL, &v.Description, &headers, &envKeys, &headerKeys, &secret, &v.InjectionRisk, &managed, &v.DefaultToolAccess, &enabled, &v.HealthStatus, &v.HealthCheckedAt, &v.HealthLatencyMS, &v.HealthError, &v.ToolsCount, &v.ToolsDiscoveredAt, &v.CreatedBy, &v.CreatedAt, &v.UpdatedAt, &allWorkspaces, &shared)
	if err != nil {
		return v, err
	}
	v.Args = parseVector(args)
	v.Env = parseMap(env)
	v.Headers = parseMap(headers)
	v.SecretEnvKeys = parseVector(envKeys)
	v.SecretHeaderKeys = parseVector(headerKeys)
	v.HasSecret = secret != nil
	v.Managed = managed != 0
	v.Enabled = enabled != 0
	v.AllWorkspaces = allWorkspaces != 0
	v.SharedWorkspaceIDs = parseVector(shared)
	return v, nil
}
func (r *Registry) Create(ctx context.Context, n mcp.NewServerRow) (mcp.ServerDetail, error) {
	return r.create(ctx, n, nil)
}

func (r *Registry) CreateScoped(ctx context.Context, n mcp.NewServerRow, scope ScopePatch) (mcp.ServerDetail, error) {
	return r.create(ctx, n, &scope)
}

func (r *Registry) create(ctx context.Context, n mcp.NewServerRow, scope *ScopePatch) (mcp.ServerDetail, error) {
	id, stamp := core.NewID(), now()
	insert := func(exec func(context.Context, string, ...any) (sql.Result, error)) error {
		_, err := exec(ctx, `INSERT INTO mcp_servers(id,workspace_id,name,command,args_json,env_json,enabled,created_by,created_at,updated_at,transport,url,description,headers_json,secret_ref,secret_env_keys,secret_header_keys,injection_risk,managed,default_tool_access) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1,?)`, id, n.WorkspaceID, n.Name, n.Command, vector(n.Args), stringMap(n.Env), n.Enabled, n.CreatedBy, stamp, stamp, n.Transport, n.URL, n.Description, stringMap(n.Headers), n.SecretRef, vector(n.SecretEnvKeys), vector(n.SecretHeaderKeys), n.InjectionRisk, n.DefaultToolAccess)
		return uniqueError("create mcp server", "an MCP server with this name already exists in the workspace", err)
	}
	if scope == nil {
		if err := insert(r.store.Writer.ExecContext); err != nil {
			return mcp.ServerDetail{}, err
		}
		return r.Get(ctx, id)
	}

	hasScope, err := r.HasWorkspaceScope(ctx)
	if err != nil {
		return mcp.ServerDetail{}, err
	}
	var created mcp.ServerDetail
	err = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if err := insert(tx.ExecContext); err != nil {
			return err
		}
		saved, err := scopeChange(ctx, tx, id, hasScope, *scope)
		if err != nil {
			return err
		}
		if saved != nil {
			if err := saved.write(ctx, tx, id); err != nil {
				return err
			}
		}
		created, err = getServer(ctx, tx, id, hasScope)
		return err
	})
	return created, dbError("create mcp server", err)
}
func (r *Registry) Get(ctx context.Context, id string) (mcp.ServerDetail, error) {
	return getServer(ctx, r.store.Reader, id, false)
}

func (r *Registry) GetWithScope(ctx context.Context, id string) (mcp.ServerDetail, error) {
	hasScope, err := r.HasWorkspaceScope(ctx)
	if err != nil {
		return mcp.ServerDetail{}, err
	}
	return getServer(ctx, r.store.Reader, id, hasScope)
}

type serverQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func getServer(ctx context.Context, q serverQueryer, id string, hasScope bool) (mcp.ServerDetail, error) {
	columns := serverColumns + homeScopeColumns
	if hasScope {
		columns = serverColumns + savedScopeColumns
	}
	v, err := readServer(q.QueryRowContext(ctx, `SELECT `+columns+` FROM mcp_servers s WHERE s.id=?`, id))
	return v, dbError("mcp server", err)
}
func (r *Registry) list(ctx context.Context, where string, args ...any) ([]mcp.ServerDetail, error) {
	return r.queryServers(ctx, `SELECT `+serverColumns+homeScopeColumns+` FROM mcp_servers WHERE `+where+` ORDER BY name`, args...)
}
func (r *Registry) queryServers(ctx context.Context, query string, args ...any) ([]mcp.ServerDetail, error) {
	rows, err := r.store.Reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, dbError("mcp servers", err)
	}
	defer rows.Close()
	out := []mcp.ServerDetail{}
	for rows.Next() {
		v, err := readServer(rows)
		if err != nil {
			return nil, dbError("mcp servers", err)
		}
		out = append(out, v)
	}
	return out, dbError("mcp servers", rows.Err())
}
func (r *Registry) ListForWorkspace(ctx context.Context, id string) ([]mcp.ServerDetail, error) {
	return r.list(ctx, "workspace_id=?", id)
}

// HasWorkspaceScope accepts the preceding home-only schema and rejects a
// partially installed sharing migration.
func (r *Registry) HasWorkspaceScope(ctx context.Context) (bool, error) {
	var column, links bool
	err := r.store.Reader.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM pragma_table_info('mcp_servers') WHERE name='all_workspaces'),
		EXISTS (SELECT 1 FROM sqlite_master WHERE type='table' AND name='mcp_server_workspaces')`).Scan(&column, &links)
	if err != nil {
		return false, dbError("mcp workspace scope schema", err)
	}
	if column != links {
		return false, core.Error{Kind: core.Internal, Detail: "incomplete MCP workspace scope schema"}
	}
	return column, nil
}

// availableIn is the same predicate for catalog listing, explicit invocation
// and by-ID discovery. The workspace expression is supplied by these queries.
func availableIn(workspace string) string {
	shared := func(alias string) string {
		return `(` + alias + `.managed=1 AND ` + workspace + `<>?2
		  AND EXISTS (SELECT 1 FROM workspaces w WHERE w.id=` + workspace + ` AND w.archived=0)
		  AND (` + alias + `.all_workspaces=1 OR EXISTS (
		    SELECT 1 FROM mcp_server_workspaces l WHERE l.server_id=` + alias + `.id AND l.workspace_id=` + workspace + `
		  )))`
	}
	return `((s.workspace_id=` + workspace + ` OR ` + shared("s") + `) AND NOT EXISTS (
		SELECT 1 FROM mcp_servers o WHERE o.name=s.name AND o.id<>s.id AND s.workspace_id<>` + workspace + `
		AND (o.workspace_id=` + workspace + ` OR (` + shared("o") + ` AND
		    (o.created_at,o.id)<(s.created_at,s.id)))))`
}

// ListForWorkspaceLibrary is the governed catalog, including opted-in shares.
// Native launchers continue to use the home-only selector.
func (r *Registry) ListForWorkspaceLibrary(ctx context.Context, workspace string) ([]mcp.ServerDetail, error) {
	available, err := r.HasWorkspaceScope(ctx)
	if err != nil {
		return nil, err
	}
	if !available {
		return r.ListForWorkspace(ctx, workspace)
	}
	return r.queryServers(ctx, `SELECT `+serverColumns+savedScopeColumns+
		` FROM mcp_servers s WHERE `+availableIn("?1")+` ORDER BY s.name`, workspace, workspaces.ScratchWorkspaceID)
}

func (r *Registry) IsAvailable(ctx context.Context, serverID, workspace string) (bool, error) {
	hasScope, err := r.HasWorkspaceScope(ctx)
	if err != nil {
		return false, err
	}
	var available bool
	if !hasScope {
		err = r.store.Reader.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM mcp_servers WHERE id=? AND workspace_id=?)`, serverID, workspace).Scan(&available)
	} else {
		err = r.store.Reader.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM mcp_servers s WHERE s.id=?3 AND `+
			availableIn("?1")+`)`, workspace, workspaces.ScratchWorkspaceID, serverID).Scan(&available)
	}
	return available, dbError("mcp server scope", err)
}

// SharedWorkspace returns one reachable non-home membership for by-ID reads.
// A call with an explicit workspace must instead check that exact destination.
func (r *Registry) SharedWorkspace(ctx context.Context, serverID, userID string) (string, error) {
	hasScope, err := r.HasWorkspaceScope(ctx)
	if err != nil || !hasScope {
		return "", err
	}
	var workspace string
	err = r.store.Reader.QueryRowContext(ctx, `SELECT coalesce((
		SELECT m.workspace_id FROM workspace_members m JOIN mcp_servers s ON s.id=?1
		WHERE m.user_id=?3 AND m.role IN ('viewer','editor','admin') AND m.workspace_id<>s.workspace_id
		  AND `+availableIn("m.workspace_id")+` ORDER BY m.workspace_id LIMIT 1),'')`,
		serverID, workspaces.ScratchWorkspaceID, userID).Scan(&workspace)
	return workspace, dbError("mcp shared workspace", err)
}

// SharedWorkspaces returns reachable non-home candidates for by-ID reads.
// A call with an explicit workspace must instead check that exact destination.
func (r *Registry) SharedWorkspaces(ctx context.Context, serverID, userID string) ([]string, error) {
	hasScope, err := r.HasWorkspaceScope(ctx)
	if err != nil || !hasScope {
		return nil, err
	}
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT m.workspace_id FROM workspace_members m JOIN mcp_servers s ON s.id=?1
		WHERE m.user_id=?3 AND m.role IN ('viewer','editor','admin') AND m.workspace_id<>s.workspace_id
		  AND `+availableIn("m.workspace_id")+` ORDER BY m.workspace_id`, serverID, workspaces.ScratchWorkspaceID, userID)
	if err != nil {
		return nil, dbError("mcp shared workspaces", err)
	}
	defer rows.Close()
	var candidates []string
	for rows.Next() {
		var workspace string
		if err := rows.Scan(&workspace); err != nil {
			return nil, dbError("mcp shared workspaces", err)
		}
		candidates = append(candidates, workspace)
	}
	return candidates, dbError("mcp shared workspaces", rows.Err())
}

func (r *Registry) ListAllManaged(ctx context.Context) ([]mcp.ServerDetail, error) {
	return r.list(ctx, "managed=1")
}

type ServerPatch struct {
	Name, Description, Command, URL, InjectionRisk, DefaultToolAccess *string
	Args                                                              *[]string
	Env, Headers                                                      *map[string]string
	Enabled                                                           *bool
	Scope                                                             *ScopePatch
}

func (r *Registry) Update(ctx context.Context, id string, p ServerPatch) (mcp.ServerDetail, error) {
	updated, _, err := r.UpdateWithScopeChange(ctx, id, p)
	return updated, err
}

// UpdateWithScopeChange reports whether the transaction committed a change to workspace scope.
func (r *Registry) UpdateWithScopeChange(ctx context.Context, id string, p ServerPatch) (mcp.ServerDetail, bool, error) {
	hasScope, err := r.HasWorkspaceScope(ctx)
	if err != nil {
		return mcp.ServerDetail{}, false, err
	}
	var updated mcp.ServerDetail
	var scopeChanged bool
	err = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var scope *savedScope
		if p.Scope != nil {
			// Resolve omitted fields again under the writer reservation.
			var err error
			scope, err = scopeChange(ctx, tx, id, hasScope, *p.Scope)
			if err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE mcp_servers SET name=COALESCE(?,name),description=COALESCE(?,description),command=COALESCE(?,command),url=COALESCE(?,url),injection_risk=COALESCE(?,injection_risk),default_tool_access=COALESCE(?,default_tool_access),args_json=COALESCE(?,args_json),env_json=COALESCE(?,env_json),headers_json=COALESCE(?,headers_json),enabled=COALESCE(?,enabled),updated_at=? WHERE id=?`,
			p.Name, p.Description, p.Command, p.URL, p.InjectionRisk, p.DefaultToolAccess,
			optionalVector(p.Args), optionalMap(p.Env), optionalMap(p.Headers), p.Enabled, now(), id)
		if err != nil {
			return uniqueError("update mcp server", "an MCP server with this name already exists in the workspace", err)
		}
		if scope != nil {
			if err := scope.write(ctx, tx, id); err != nil {
				return err
			}
			scopeChanged = true
		}
		updated, err = getServer(ctx, tx, id, hasScope)
		return err
	})
	return updated, scopeChanged && err == nil, dbError("update mcp server", err)
}
func (r *Registry) SetSecretMeta(ctx context.Context, id string, ref *string, env, headers []string) error {
	_, err := r.store.Writer.ExecContext(ctx, `UPDATE mcp_servers SET secret_ref=?,secret_env_keys=?,secret_header_keys=?,updated_at=? WHERE id=?`, ref, vector(env), vector(headers), now(), id)
	return dbError("update mcp secret meta", err)
}
func (r *Registry) SetHealth(ctx context.Context, id, status string, latency *int64, failure *string) error {
	_, err := r.store.Writer.ExecContext(ctx, `UPDATE mcp_servers SET health_status=?,health_checked_at=?,health_latency_ms=?,health_error=? WHERE id=?`, status, now(), latency, failure, id)
	return dbError("set mcp health", err)
}
func (r *Registry) SetToolsMeta(ctx context.Context, id string, count int64) error {
	_, err := r.store.Writer.ExecContext(ctx, `UPDATE mcp_servers SET tools_count=?,tools_discovered_at=? WHERE id=?`, count, now(), id)
	return dbError("set mcp tools meta", err)
}
func (r *Registry) Delete(ctx context.Context, id string) error {
	_, err := r.store.Writer.ExecContext(ctx, `DELETE FROM mcp_servers WHERE id=?`, id)
	return dbError("delete mcp server", err)
}
