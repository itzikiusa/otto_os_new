package apiclient

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/secrets"
	"otto/internal/serdejson"
	"sort"
	"strings"
)

const environmentColumns = "id,workspace_id,name,variables_json,secret_keys_json,is_active,created_at"

func scanEnvironment(row scanner) (Environment, error) {
	var env Environment
	var created string
	var variables string
	var keys sql.NullString
	err := row.Scan(&env.ID, &env.WorkspaceID, &env.Name, &variables, &keys, &env.IsActive, &created)
	if err == nil {
		env.CreatedAt, err = chronotime.ParseRFC3339(created)
	}
	env.Variables = decodeValue(variables)
	env.SecretKeys = []string{}
	if keys.Valid {
		// Source row_to_environment decodes Vec<String> or defaults the WHOLE
		// list to empty. Go []string decoding instead permits null members and
		// can retain partially decoded entries after a type error.
		var decoded any
		if json.Unmarshal([]byte(keys.String), &decoded) == nil {
			if values, ok := decoded.([]any); ok {
				parsed := make([]string, 0, len(values))
				valid := true
				for _, value := range values {
					key, isString := value.(string)
					if !isString {
						valid = false
						break
					}
					parsed = append(parsed, key)
				}
				if valid {
					env.SecretKeys = parsed
				}
			}
		}
	}
	return env, err
}
func loadBlob(store secrets.SecretStore, ref string) map[string]string {
	out := map[string]string{}
	if store == nil {
		return out
	}
	raw, ok, err := store.Get(ref)
	if err == nil && ok {
		parsed, parseErr := serdejson.ParseStringMap([]byte(raw))
		if parseErr == nil {
			out = parsed
		}
	}
	if out == nil {
		out = map[string]string{}
	}
	return out
}
func storeBlob(store secrets.SecretStore, ref string, blob map[string]string) error {
	if store == nil {
		return core.Error{Kind: core.Internal, Detail: "secret store is unavailable"}
	}
	if len(blob) == 0 {
		return store.Delete(ref)
	}
	return store.Put(ref, jsonText(blob))
}
func (r *Repository) GetEnvironment(ctx context.Context, wid, id string) (Environment, error) {
	env, e := scanEnvironment(r.store.Reader.QueryRowContext(ctx, "SELECT "+environmentColumns+" FROM api_environments WHERE workspace_id=? AND id=?", wid, id))
	if e != nil {
		return env, repoError("api environment", e)
	}
	return env, nil
}
func (r *Repository) ListEnvironments(ctx context.Context, wid string) ([]Environment, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+environmentColumns+" FROM api_environments WHERE workspace_id=? ORDER BY name", wid)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Environment{}
	for rows.Next() {
		env, e := scanEnvironment(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, env)
	}
	return out, rows.Err()
}
func hasKey(keys []string, key string) bool {
	for _, k := range keys {
		if key == k {
			return true
		}
	}
	return false
}
func (r *Repository) SaveEnvironment(ctx context.Context, wid, id string, in UpsertEnvironment, store secrets.SecretStore) (Environment, error) {
	create := id == ""
	keys := []string{}
	blob := map[string]string{}
	var previous map[string]string
	if !create {
		old, e := r.GetEnvironment(ctx, wid, id)
		if e != nil {
			return Environment{}, e
		}
		keys = old.SecretKeys
		blob = loadBlob(store, EnvironmentSecretRef(id))
		previous = make(map[string]string, len(blob))
		for k, v := range blob {
			previous[k] = v
		}
	} else {
		id = core.NewID()
	}
	if in.SecretKeys != nil {
		keys = append([]string{}, (*in.SecretKeys)...)
	}
	renameKeys := make([]string, 0, len(in.SecretRenames))
	for k := range in.SecretRenames {
		renameKeys = append(renameKeys, k)
	}
	sort.Strings(renameKeys)
	// Phase 1: extract all renamed sources before writing targets so swaps
	// (A->B, B->A) and chains (A->B, B->C) never drop values; Phase 2: apply
	// moved entries onto targets (clearing stale targets on empty source).
	type secretMove struct {
		next  string
		value string
		ok    bool
	}
	moved := make([]secretMove, 0, len(renameKeys))
	for _, old := range renameKeys {
		next := in.SecretRenames[old]
		if old == next || !hasKey(keys, next) {
			continue
		}
		value, ok := blob[old]
		delete(blob, old)
		moved = append(moved, secretMove{next: next, value: value, ok: ok})
	}
	for _, m := range moved {
		if m.ok {
			blob[m.next] = m.value
		} else {
			delete(blob, m.next)
		}
	}
	for k := range blob {
		if !hasKey(keys, k) {
			delete(blob, k)
		}
	}
	for k, v := range in.SecretValues {
		if hasKey(keys, k) {
			blob[k] = v
		}
	}
	variables := in.Variables
	if variables == nil {
		variables = map[string]any{}
	}
	if m, ok := in.Variables.(map[string]any); ok {
		clean := map[string]any{}
		for k, v := range m {
			if !hasKey(keys, k) {
				clean[k] = v
			}
		}
		variables = clean
	}
	if !create {
		if e := storeBlob(store, EnvironmentSecretRef(id), blob); e != nil {
			return Environment{}, e
		}
	}
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if create {
			_, e := tx.ExecContext(ctx, "INSERT INTO api_environments(id,workspace_id,name,variables_json,secret_keys_json,is_active,created_at) VALUES(?,?,?,?,?,0,?)", id, wid, strings.TrimSpace(in.Name), jsonText(variables), jsonText(keys), chronotime.Now().RFC3339())
			return e
		}
		result, e := tx.ExecContext(ctx, "UPDATE api_environments SET name=?,variables_json=?,secret_keys_json=? WHERE workspace_id=? AND id=?", strings.TrimSpace(in.Name), jsonText(variables), jsonText(keys), wid, id)
		if e != nil {
			return e
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return core.Error{Kind: core.NotFound, Detail: "api environment"}
		}
		return nil
	})
	if e != nil {
		var ce core.Error
		if !create && (!errors.As(e, &ce) || ce.Kind != core.NotFound) {
			if rollback := storeBlob(store, EnvironmentSecretRef(id), previous); rollback != nil {
				return Environment{}, rollback
			}
		}
		return Environment{}, repoError("save api environment", e)
	}
	if create {
		if e = storeBlob(store, EnvironmentSecretRef(id), blob); e != nil {
			return Environment{}, e
		}
	}
	return r.GetEnvironment(ctx, wid, id)
}
func (r *Repository) ActivateEnvironment(ctx context.Context, wid, id string) error {
	return r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var found string
		if e := tx.QueryRowContext(ctx, "SELECT id FROM api_environments WHERE workspace_id=? AND id=?", wid, id).Scan(&found); e != nil {
			return repoError("api environment", e)
		}
		if _, e := tx.ExecContext(ctx, "UPDATE api_environments SET is_active=0 WHERE workspace_id=?", wid); e != nil {
			return e
		}
		_, e := tx.ExecContext(ctx, "UPDATE api_environments SET is_active=1 WHERE workspace_id=? AND id=?", wid, id)
		return e
	})
}
func (r *Repository) ResolveEnvironment(ctx context.Context, wid string, id *string, store secrets.SecretStore) (map[string]any, error) {
	var env Environment
	var e error
	if id != nil {
		env, e = r.GetEnvironment(ctx, wid, *id)
	} else {
		env, e = scanEnvironment(r.store.Reader.QueryRowContext(ctx, "SELECT "+environmentColumns+" FROM api_environments WHERE workspace_id=? AND is_active=1 LIMIT 1", wid))
		if errors.Is(e, sql.ErrNoRows) {
			return map[string]any{}, nil
		}
	}
	if e != nil {
		return nil, e
	}
	out := map[string]any{}
	if v, ok := env.Variables.(map[string]any); ok {
		out = cloneObject(v)
	}
	if len(env.SecretKeys) > 0 {
		blob := loadBlob(store, EnvironmentSecretRef(env.ID))
		for _, k := range env.SecretKeys {
			if v, ok := blob[k]; ok {
				out[k] = v
			}
		}
	}
	return out, nil
}
func (r *Repository) DeleteEnvironment(ctx context.Context, wid, id string, store secrets.SecretStore) error {
	if _, e := r.GetEnvironment(ctx, wid, id); e != nil {
		return e
	}
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "DELETE FROM api_environments WHERE workspace_id=? AND id=?", wid, id)
		return e
	})
	if e == nil && store != nil {
		_ = store.Delete(EnvironmentSecretRef(id))
	}
	return e
}
