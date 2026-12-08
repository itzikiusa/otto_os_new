package apiclient

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/secrets"
	"reflect"
	"strings"
)

type SecuredCounts struct {
	RequestsSecured        int `json:"requests_secured"`
	EnvironmentKeysSecured int `json:"env_keys_secured"`
}

// SecureAll is the explicit legacy migration sweep. It shares the Save/Delete/
// OAuth per-request guard, re-reads each row under it, and never runs on boot.
// Source commits each credential store write before its row update. Earlier
// rows and a written blob are retained on later failure; there is no bulk rollback.
func (r *Repository) SecureAll(ctx context.Context, wid string, store secrets.SecretStore) (SecuredCounts, error) {
	result := SecuredCounts{}
	requests, e := r.ListRequests(ctx, wid, nil)
	if e != nil {
		return result, e
	}
	for _, q := range requests {
		changed, e := r.secureAllRequest(ctx, wid, q.ID, store)
		if e != nil {
			return result, e
		}
		if changed {
			result.RequestsSecured++
		}
	}
	environments, e := r.secureAllEnvironments(ctx, wid)
	if e != nil {
		return result, e
	}
	for _, env := range environments {
		if e = ctx.Err(); e != nil {
			return result, e
		}
		variables, ok := env.orderedVariables.(*orderedjson.Object)
		if !ok {
			continue
		}
		names := []string{}
		variables.Range(func(k string, v any) bool {
			value, ok := v.(string)
			if secureAllSecretShaped(k) && ok && value != "" && !hasKey(env.SecretKeys, k) {
				names = append(names, k)
			}
			return true
		})
		if len(names) == 0 {
			continue
		}
		own := EnvironmentSecretRef(env.ID)
		blob := loadBlob(store, own)
		if e = ctx.Err(); e != nil {
			return result, e
		}
		keys := append([]string{}, env.SecretKeys...)
		for _, k := range names {
			value, _ := variables.Get(k)
			blob[k] = value.(string)
			keys = append(keys, k)
		}
		if e = storeBlob(store, own, blob); e != nil {
			return result, e
		}
		if e = ctx.Err(); e != nil {
			return result, e
		}
		clean := orderedjson.New()
		variables.Range(func(k string, v any) bool {
			if !hasKey(keys, k) {
				clean.Set(k, v)
			}
			return true
		})
		cleanJSON, e := orderedjson.Marshal(clean)
		if e != nil {
			return result, core.Error{Kind: core.Internal, Detail: "serialize environment variables: " + e.Error()}
		}
		e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
			_, e := tx.ExecContext(ctx, `UPDATE api_environments SET variables_json=?,secret_keys_json=? WHERE id=?`, string(cleanJSON), jsonText(keys), env.ID)
			if e != nil {
				return repoError("update api environment", e)
			}
			return nil
		})
		if e != nil {
			return result, e
		}
		if _, e = r.GetEnvironment(ctx, wid, env.ID); e != nil {
			return result, e
		}
		result.EnvironmentKeysSecured += len(names)
	}
	return result, nil
}
func (r *Repository) secureAllRequest(ctx context.Context, wid, id string, store secrets.SecretStore) (bool, error) {
	unlock := guardRequest(id)
	defer unlock()
	if e := ctx.Err(); e != nil {
		return false, e
	}
	q, extras, e := r.secureAllCurrentRequest(ctx, wid, id)
	if e != nil {
		return false, e
	}
	own := RequestSecretRef(q.ID)
	existing, e := loadBlobChecked(store, own)
	if e != nil {
		return false, e
	}
	if e = ctx.Err(); e != nil {
		return false, e
	}
	auth, blob, e := SplitAuthSecrets(q.Auth, own, existing)
	if e != nil {
		return false, core.Error{Kind: core.Internal, Detail: e.Error()}
	}
	if reflect.DeepEqual(auth, q.Auth) {
		return false, nil
	}
	if e = storeBlob(store, own, blob); e != nil {
		return false, e
	}
	if e = ctx.Err(); e != nil {
		return false, e
	}
	e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `UPDATE api_requests SET collection_id=?,name=?,method=?,url=?,headers_json=?,query_json=?,body_mode=?,body=?,auth_json=?,ssh_connection_id=?,extras_json=?,updated_at=? WHERE id=?`, q.CollectionID, q.Name, q.Method, q.URL, requestValueText(q.Headers, q.valueOrder.headers), requestValueText(q.Query, q.valueOrder.query), q.BodyMode, q.Body, requestValueText(auth, q.valueOrder.auth), q.SSHConnectionID, extras, chronotime.Now().RFC3339(), q.ID)
		if e != nil {
			return repoError("update api request", e)
		}
		return nil
	})
	if e != nil {
		return false, e
	}
	_, e = r.GetRequest(ctx, wid, id)
	return e == nil, e
}

// Source uses to_ascii_lowercase, so Unicode lookalikes must not cause extra
// variables to migrate. Values are never inspected for this name heuristic.
func secureAllSecretShaped(key string) bool {
	b := []byte(key)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	k := string(b)
	for _, needle := range []string{"token", "secret", "passw", "apikey", "api_key", "api-key", "authorization", "credential"} {
		if strings.Contains(k, needle) {
			return true
		}
	}
	return false
}

// The extra selected column is captured by the SAME row read as the existing
// DTO scanner. There is no per-environment refetch or new environment lock.
// Source's full daemon links serde_json preserve_order through otto-design.
type secureAllJSONRow struct {
	source scanner
	raw    sql.NullString
}

func (s *secureAllJSONRow) Scan(dest ...any) error { return s.source.Scan(append(dest, &s.raw)...) }

type secureAllEnvironment struct {
	Environment
	orderedVariables any
}

func (r *Repository) secureAllEnvironments(ctx context.Context, wid string) ([]secureAllEnvironment, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+environmentColumns+",variables_json FROM api_environments WHERE workspace_id=? ORDER BY name", wid)
	if e != nil {
		return nil, repoError("api environments", e)
	}
	defer rows.Close()
	out := []secureAllEnvironment{}
	for rows.Next() {
		captured := &secureAllJSONRow{source: rows}
		env, e := scanEnvironment(captured)
		if e != nil {
			return nil, e
		}
		value, e := orderedjson.Decode([]byte(captured.raw.String))
		if e != nil {
			return nil, core.Error{Kind: core.Internal, Detail: "bad json column: " + e.Error()}
		}
		out = append(out, secureAllEnvironment{env, value})
	}
	if e = rows.Err(); e != nil {
		return nil, repoError("api environments", e)
	}
	return out, nil
}
func (r *Repository) secureAllCurrentRequest(ctx context.Context, wid, id string) (Request, any, error) {
	captured := &secureAllJSONRow{source: r.store.Reader.QueryRowContext(ctx, "SELECT "+requestColumns+",extras_json FROM api_requests WHERE workspace_id=? AND id=?", wid, id)}
	q, e := scanRequest(captured)
	if e != nil {
		var ce core.Error
		if errors.As(e, &ce) {
			return q, nil, e
		}
		return q, nil, repoError("api request", e)
	}
	var extras any
	if captured.raw.Valid {
		value, e := orderedjson.Decode([]byte(captured.raw.String))
		if e != nil {
			return q, nil, core.Error{Kind: core.Internal, Detail: "bad json column: " + e.Error()}
		}
		raw, e := orderedjson.Marshal(value)
		if e != nil {
			return q, nil, e
		}
		extras = string(raw)
	}
	return q, extras, nil
}
