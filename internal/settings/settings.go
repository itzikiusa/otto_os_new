// Package settings persists dynamic JSON preferences with a short, bounded
// process-wide read cache. It does not cache across independent database pools.
package settings

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/state"
)

const (
	OttoMCPEnabledKey   = "otto_mcp_enabled"
	PRDraftModelKey     = "pr_draft_model"
	PRDraftModelDefault = "haiku"
	DefaultProviderKey  = "default_provider"
)

func OttoMCPEnabledFor(value json.RawMessage, workspaceID string) bool {
	raw := bytes.TrimSpace(value)
	if bytes.Equal(raw, []byte("true")) {
		return true
	}
	if bytes.Equal(raw, []byte("false")) {
		return false
	}
	var object map[string]json.RawMessage
	if e := json.Unmarshal(raw, &object); e != nil {
		return true
	}
	entry := bytes.TrimSpace(object[workspaceID])
	if bytes.Equal(entry, []byte("false")) {
		return false
	}
	return true
}
func PRDraftModelFrom(value json.RawMessage) string {
	var s string
	if e := json.Unmarshal(value, &s); e == nil {
		s = strings.TrimSpace(s)
		if s != "" {
			return s
		}
	}
	return PRDraftModelDefault
}

type SettingsRepo struct{ pool *state.Store }

func New(pool *state.Store) *SettingsRepo { return &SettingsRepo{pool: pool} }

type cacheKey struct {
	pool *state.Store
	key  string
}
type cacheEntry struct {
	at    time.Time
	value json.RawMessage
}

var cache = struct {
	sync.Mutex
	values map[cacheKey]cacheEntry
}{values: make(map[cacheKey]cacheEntry)}

func (r *SettingsRepo) invalidate(key string) {
	cache.Lock()
	delete(cache.values, cacheKey{r.pool, key})
	cache.Unlock()
}
func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func checked(raw string) (json.RawMessage, error) {
	data := json.RawMessage(raw)
	if _, e := serdejson.ParseValue(data); e != nil {
		message := e.Error()
		var source *serdejson.Error
		if errors.As(e, &source) {
			message = source.Plain()
		}
		return nil, core.Error{Kind: core.Internal, Detail: "bad json column: " + message}
	}
	return data, nil
}
func encoded(value json.RawMessage) (string, error) {
	if value == nil {
		return "null", nil
	}
	var b bytes.Buffer
	if e := json.Compact(&b, value); e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "bad json column: " + e.Error()}
	}
	return b.String(), nil
}
func (r *SettingsRepo) Get(ctx context.Context, key string) (json.RawMessage, error) {
	var raw string
	e := r.pool.Reader.QueryRowContext(ctx, "SELECT value_json FROM settings WHERE key = ?", key).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("setting", e)
	}
	return checked(raw)
}
func (r *SettingsRepo) GetCached(ctx context.Context, key string, ttl time.Duration) (json.RawMessage, error) {
	ck := cacheKey{r.pool, key}
	cache.Lock()
	entry, ok := cache.values[ck]
	if ok && time.Since(entry.at) < ttl {
		v := bytes.Clone(entry.value)
		cache.Unlock()
		return v, nil
	}
	cache.Unlock()
	v, e := r.Get(ctx, key)
	if e != nil {
		return nil, e
	}
	cache.Lock()
	if len(cache.values) > 256 {
		clear(cache.values)
	}
	cache.values[ck] = cacheEntry{at: time.Now(), value: bytes.Clone(v)}
	cache.Unlock()
	return v, nil
}

const upsert = `INSERT INTO settings (key, value_json) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value_json = excluded.value_json`

func (r *SettingsRepo) Put(ctx context.Context, key string, value json.RawMessage) error {
	r.invalidate(key)
	defer r.invalidate(key)
	v, e := encoded(value)
	if e != nil {
		return e
	}
	e = r.pool.WithWrite(ctx, func(tx *sql.Tx) error { _, e := tx.ExecContext(ctx, upsert, key, v); return e })
	return dbError("put setting", e)
}
func (r *SettingsRepo) PutMany(ctx context.Context, values map[string]json.RawMessage) error {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
		r.invalidate(k)
	}
	sort.Strings(keys)
	defer func() {
		for _, k := range keys {
			r.invalidate(k)
		}
	}()
	entered, completed := false, false
	e := r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		entered = true
		for _, key := range keys {
			v, e := encoded(values[key])
			if e != nil {
				return e
			}
			if _, e = tx.ExecContext(ctx, upsert, key, v); e != nil {
				return dbError("put setting", e)
			}
		}
		completed = true
		return nil
	})
	if e == nil {
		return nil
	}
	if !entered {
		return dbError("put settings tx", e)
	}
	if completed {
		return dbError("put settings commit", e)
	}
	return e
}
func (r *SettingsRepo) Delete(ctx context.Context, key string) error {
	r.invalidate(key)
	defer r.invalidate(key)
	e := r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", key)
		return e
	})
	return dbError("delete setting", e)
}
func (r *SettingsRepo) All(ctx context.Context) (map[string]json.RawMessage, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, "SELECT key, value_json FROM settings")
	if e != nil {
		return nil, dbError("settings", e)
	}
	defer rows.Close()
	out := make(map[string]json.RawMessage)
	for rows.Next() {
		var key, raw string
		if e = rows.Scan(&key, &raw); e != nil {
			return nil, dbError("settings", e)
		}
		v, e := checked(raw)
		if e != nil {
			return nil, e
		}
		out[key] = v
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("settings", e)
	}
	return out, nil
}
