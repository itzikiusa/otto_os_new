package mcprepo

import (
	"context"
	"database/sql"
	"fmt"

	"otto/internal/access"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/mcp/valuejson"
	"otto/internal/sessionmcp"
	"otto/internal/state"
)

type Legacy struct{ store *state.Store }

func NewLegacy(store *state.Store) *Legacy { return &Legacy{store: store} }

const legacyNameConflict = "an MCP server with this name already exists in the workspace"

const legacyColumns = `id,workspace_id,name,command,args_json,env_json,secret_env_keys,secret_ref,enabled,created_by,created_at,updated_at`

func readLegacy(row scanner) (mcp.LegacyServer, error) {
	var v mcp.LegacyServer
	var args, env, keys, created, updated string
	var enabled int64
	if err := row.Scan(&v.ID, &v.WorkspaceID, &v.Name, &v.Command, &args, &env, &keys, &v.SecretRef, &enabled, &v.CreatedBy, &created, &updated); err != nil {
		return v, err
	}
	// Source first parses these two columns as Value (syntax errors propagate),
	// then converts the typed collection with an all-or-empty fallback.
	if _, err := parseJSON(args); err != nil {
		return v, err
	}
	if _, err := parseJSON(env); err != nil {
		return v, err
	}
	v.Args = parseVector(args)
	v.Env = parseMap(env)
	v.SecretEnvKeys = parseVector(keys)
	v.Enabled = enabled != 0
	var err error
	if v.CreatedAt, err = chronotime.ParseRFC3339(created); err != nil {
		return v, fmt.Errorf("bad timestamp: %w", err)
	}
	if v.UpdatedAt, err = chronotime.ParseRFC3339(updated); err != nil {
		return v, fmt.Errorf("bad timestamp: %w", err)
	}
	return v, nil
}
func (r *Legacy) Create(ctx context.Context, n mcp.NewLegacyServer) (mcp.LegacyServer, error) {
	id, stamp := core.NewID(), now()
	_, err := r.store.Writer.ExecContext(ctx, `INSERT INTO mcp_servers(id,workspace_id,name,command,args_json,env_json,enabled,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, id, n.WorkspaceID, n.Name, n.Command, vector(n.Args), stringMap(n.Env), n.Enabled, n.CreatedBy, stamp, stamp)
	if err != nil {
		return mcp.LegacyServer{}, uniqueError("create mcp server", legacyNameConflict, err)
	}
	return r.Get(ctx, id)
}

// CreateNative prepares optional platform credentials before acquiring the
// SQLite writer, then publishes the row, reference, and Legacy owner policy
// together. Its caller owns staged credential cleanup if publication fails.
func (r *Legacy) CreateNative(ctx context.Context, n mcp.NewLegacyServer, prepareSecrets func(string) (*string, []string, error)) (mcp.LegacyServer, error) {
	id := core.NewID()
	var ref *string
	var keys []string
	if prepareSecrets != nil {
		// Preserve the usual duplicate-name conflict even if the platform store
		// is unavailable. The INSERT still checks uniqueness for racing writes.
		var exists bool
		err := r.store.Reader.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mcp_servers WHERE workspace_id=? AND name=?) OR
			EXISTS(SELECT 1 FROM mcp_servers WHERE id=?)`, n.WorkspaceID, n.Name, id).Scan(&exists)
		if err != nil {
			return mcp.LegacyServer{}, dbError("check Direct MCP server", err)
		}
		if exists {
			return mcp.LegacyServer{}, core.Error{Kind: core.Conflict, Detail: legacyNameConflict}
		}
		ref, keys, err = prepareSecrets(id)
		if err != nil {
			return mcp.LegacyServer{}, err
		}
	}

	stamp := now()
	var row mcp.LegacyServer
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO mcp_servers(id,workspace_id,name,command,args_json,env_json,enabled,created_by,created_at,updated_at,managed,transport,secret_ref,secret_env_keys)
			VALUES(?,?,?,?,?,?,?,?,?,?,0,'stdio',?,?)`, id, n.WorkspaceID, n.Name, n.Command, vector(n.Args), stringMap(n.Env), n.Enabled, n.CreatedBy, stamp, stamp, ref, vector(keys))
		if err != nil {
			return uniqueError("create mcp server", legacyNameConflict, err)
		}
		if err = access.InitializeNativeMCPOwnerPolicy(ctx, tx, id, n.CreatedBy); err != nil {
			return err
		}
		row, err = readLegacy(tx.QueryRowContext(ctx, `SELECT `+legacyColumns+` FROM mcp_servers WHERE id=?`, id))
		return dbError("mcp server", err)
	})
	return row, err
}

func (r *Legacy) Get(ctx context.Context, id string) (mcp.LegacyServer, error) {
	v, err := readLegacy(r.store.Reader.QueryRowContext(ctx, `SELECT `+legacyColumns+` FROM mcp_servers WHERE id=?`, id))
	return v, dbError("mcp server", err)
}
func (r *Legacy) list(ctx context.Context, where, ws string) ([]mcp.LegacyServer, error) {
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT `+legacyColumns+` FROM mcp_servers WHERE `+where+` ORDER BY name`, ws)
	if err != nil {
		return nil, dbError("mcp servers", err)
	}
	defer rows.Close()
	out := []mcp.LegacyServer{}
	for rows.Next() {
		v, err := readLegacy(rows)
		if err != nil {
			return nil, dbError("mcp servers", err)
		}
		out = append(out, v)
	}
	return out, dbError("mcp servers", rows.Err())
}
func (r *Legacy) ListForWorkspace(ctx context.Context, ws string) ([]mcp.LegacyServer, error) {
	return r.list(ctx, `workspace_id=?`, ws)
}
func (r *Legacy) ListEnabled(ctx context.Context, ws string) ([]mcp.LegacyServer, error) {
	return r.list(ctx, `workspace_id=? AND enabled=1 AND NOT EXISTS(SELECT 1 FROM resource_access_policies p WHERE p.resource_kind='mcp_server' AND p.resource_id=mcp_servers.id AND p.mode='enforced')`, ws)
}

type LegacyPatch struct {
	Name, Command *string
	Args          *[]string
	Env           *map[string]string
	Enabled       *bool
}

func (r *Legacy) Update(ctx context.Context, id string, p LegacyPatch) (mcp.LegacyServer, error) {
	_, err := r.store.Writer.ExecContext(ctx, `UPDATE mcp_servers SET name=COALESCE(?,name),command=COALESCE(?,command),args_json=COALESCE(?,args_json),env_json=COALESCE(?,env_json),enabled=COALESCE(?,enabled),updated_at=? WHERE id=?`, p.Name, p.Command, optionalVector(p.Args), optionalMap(p.Env), p.Enabled, now(), id)
	if err != nil {
		return mcp.LegacyServer{}, uniqueError("update mcp server", "an MCP server with this name already exists in the workspace", err)
	}
	return r.Get(ctx, id)
}
func (r *Legacy) SetSecretMeta(ctx context.Context, id string, ref *string, keys []string) (mcp.LegacyServer, error) {
	_, err := r.store.Writer.ExecContext(ctx, `UPDATE mcp_servers SET secret_ref=?,secret_env_keys=?,updated_at=? WHERE id=?`, ref, vector(keys), now(), id)
	if err != nil {
		return mcp.LegacyServer{}, dbError("update mcp server secrets", err)
	}
	return r.Get(ctx, id)
}
func (r *Legacy) Delete(ctx context.Context, id string) error {
	_, err := r.store.Writer.ExecContext(ctx, `DELETE FROM mcp_servers WHERE id=?`, id)
	return dbError("delete mcp server", err)
}

// SecretReader is the narrow existing SecretStore read contract. The key is
// source-defined mcp-{id}, not the metadata ref supplied by a row.
type SecretReader interface {
	Get(string) (string, bool, error)
}
type EnabledProvider struct {
	repo    *Legacy
	secrets SecretReader
}

func NewEnabledProvider(repo *Legacy, secrets SecretReader) *EnabledProvider {
	return &EnabledProvider{repo: repo, secrets: secrets}
}
func (p *EnabledProvider) EnabledServers(ctx context.Context, ws string) ([]sessionmcp.ServerSpec, error) {
	rows, err := p.repo.ListEnabled(ctx, ws)
	if err != nil {
		return nil, fmt.Errorf("list enabled mcp servers: %w", err)
	}
	out := make([]sessionmcp.ServerSpec, 0, len(rows))
	for _, r := range rows {
		if len(r.SecretEnvKeys) > 0 {
			blob, err := ReadSecretBlob(p.secrets, r.ID)
			if err != nil {
				return nil, err
			}
			if env, ok := blob["env"].(map[string]any); ok {
				for _, key := range r.SecretEnvKeys {
					if value, ok := env[key].(string); ok {
						r.Env[key] = value
					}
				}
			}
		}
		out = append(out, sessionmcp.ServerSpec{Name: r.Name, Command: r.Command, Args: r.Args, Env: r.Env})
	}
	return out, nil
}

// ReadSecretBlob distinguishes missing from unreadable or corrupt storage.
// This is also shared by future control-plane secret writes, which must not
// replace an unreadable existing blob with an empty one.
func ReadSecretBlob(store SecretReader, id string) (map[string]any, error) {
	if store == nil {
		return nil, fmt.Errorf("Keychain read for mcp server %s failed: secret store unavailable", id)
	}
	raw, found, err := store.Get("mcp-" + id)
	if err != nil {
		return nil, fmt.Errorf("Keychain read for mcp server %s failed: %w", id, err)
	}
	if !found {
		return map[string]any{}, nil
	}
	value, err := valuejson.Decode([]byte(raw))
	if err == nil {
		if object, ok := value.(map[string]any); ok {
			return object, nil
		}
	}
	return nil, fmt.Errorf("the stored secrets of mcp server %s don't parse", id)
}
