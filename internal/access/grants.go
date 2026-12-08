package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/state"
)

const GrantCacheTTL = 10 * time.Second

type cachedGrants struct {
	at                time.Time
	features, plugins map[string]string
}
type GrantCache struct {
	mu         sync.Mutex
	entries    map[string]cachedGrants
	loads      atomic.Uint64
	generation atomic.Uint64
	now        func() time.Time
}

func NewGrantCache() *GrantCache {
	return &GrantCache{entries: map[string]cachedGrants{}, now: time.Now}
}
func (c *GrantCache) InvalidateUser(id string) {
	c.generation.Add(1)
	c.mu.Lock()
	delete(c.entries, id)
	c.mu.Unlock()
}
func (c *GrantCache) Clear()             { c.generation.Add(1); c.mu.Lock(); clear(c.entries); c.mu.Unlock() }
func (c *GrantCache) Generation() uint64 { return c.generation.Load() }
func (c *GrantCache) Loads() uint64      { return c.loads.Load() }

// Lookup's boolean distinguishes a cached absence (nil,true) from a miss.
func (c *GrantCache) Lookup(user, key string, plugin bool) (*string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	hit, ok := c.entries[user]
	if !ok {
		return nil, false
	}
	if c.now().Sub(hit.at) > GrantCacheTTL {
		delete(c.entries, user)
		return nil, false
	}
	rows := hit.features
	if plugin {
		if hit.plugins == nil {
			return nil, false
		}
		rows = hit.plugins
	}
	v, ok := rows[key]
	if !ok {
		return nil, true
	}
	return &v, true
}
func cloneMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
func (c *GrantCache) Store(user string, started uint64, features, plugins map[string]string) {
	c.loads.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Generation() != started {
		return
	}
	if len(c.entries) >= 1024 {
		if _, ok := c.entries[user]; !ok {
			for k, v := range c.entries {
				if c.now().Sub(v.at) > GrantCacheTTL {
					delete(c.entries, k)
				}
			}
			if len(c.entries) >= 1024 {
				clear(c.entries)
			}
		}
	}
	c.entries[user] = cachedGrants{c.now(), cloneMap(features), cloneMap(plugins)}
}

type Grant struct {
	Feature    Feature    `json:"feature"`
	Capability Capability `json:"capability"`
}
type PluginGrant struct {
	Plugin     string     `json:"plugin_key"`
	Capability Capability `json:"capability"`
}
type GrantsRepo struct {
	pool        *state.Store
	invalidator auth.GrantsInvalidator
	cache       *GrantCache
}

func NewGrantsRepo(pool *state.Store) *GrantsRepo {
	return &GrantsRepo{pool: pool, invalidator: auth.NoopGrantsInvalidator{}}
}

// Configuration methods return a new handle, as Rust's by-value builders do.
func (r *GrantsRepo) WithInvalidator(inv auth.GrantsInvalidator) *GrantsRepo {
	v := *r
	if inv != nil {
		v.invalidator = inv
	}
	return &v
}
func (r *GrantsRepo) WithCache(cache *GrantCache) *GrantsRepo { v := *r; v.cache = cache; return &v }
func internal(label string, e error) error {
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func dbError(label string, e error) error {
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return internal(label, e)
}
func parseCap(stored *string) (Capability, error) {
	if stored == nil {
		return None, nil
	}
	v, ok := ParseCapability(*stored)
	if !ok {
		return None, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad capability value '%s'", *stored)}
	}
	return v, nil
}
func (r *GrantsRepo) load(ctx context.Context, user string, plugin bool) (map[string]string, error) {
	q := "SELECT feature, capability FROM user_feature_grants WHERE user_id = ?"
	label := "capability_of"
	if plugin {
		q = "SELECT plugin_key, capability FROM plugin_feature_grants WHERE user_id = ?"
		label = "capability_of_plugin"
	}
	rows, e := r.pool.Reader.QueryContext(ctx, q, user)
	if e != nil {
		return nil, internal(label, e)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var key, value string
		if e = rows.Scan(&key, &value); e != nil {
			return nil, internal(label, e)
		}
		if !plugin && key == "jenkins" {
			// Prefer a current ci row when an imported profile contains both keys.
			key = string(Ci)
			if _, exists := out[key]; exists {
				continue
			}
		}
		out[key] = value
	}
	if e = rows.Err(); e != nil {
		return nil, internal(label, e)
	}
	return out, nil
}
func (r *GrantsRepo) capability(ctx context.Context, user identity.User, key string, plugin bool) (Capability, error) {
	if user.IsRoot {
		return Admin, nil
	}
	if r.cache != nil {
		if value, hit := r.cache.Lookup(user.ID, key, plugin); hit {
			return parseCap(value)
		}
		started := r.cache.Generation()
		var features, plugins map[string]string
		var e error
		if plugin {
			plugins, e = r.load(ctx, user.ID, true)
			if e != nil {
				return None, e
			}
		}
		features, e = r.load(ctx, user.ID, false)
		if e != nil {
			return None, e
		}
		values := features
		if plugin {
			values = plugins
		}
		var stored *string
		if value, ok := values[key]; ok {
			stored = &value
		}
		r.cache.Store(user.ID, started, features, plugins)
		return parseCap(stored)
	}
	q := "SELECT capability FROM user_feature_grants WHERE user_id = ? AND feature = ?"
	label := "capability_of"
	if plugin {
		q = "SELECT capability FROM plugin_feature_grants WHERE user_id = ? AND plugin_key = ?"
		label = "capability_of_plugin"
	}
	var value string
	e := r.pool.Reader.QueryRowContext(ctx, q, user.ID, key).Scan(&value)
	if !plugin && key == string(Ci) && errors.Is(e, sql.ErrNoRows) {
		e = r.pool.Reader.QueryRowContext(ctx, q, user.ID, "jenkins").Scan(&value)
	}
	if errors.Is(e, sql.ErrNoRows) {
		return None, nil
	}
	if e != nil {
		return None, internal(label, e)
	}
	return parseCap(&value)
}
func (r *GrantsRepo) CapabilityOf(ctx context.Context, user identity.User, feature Feature) (Capability, error) {
	return r.capability(ctx, user, string(feature), false)
}
func (r *GrantsRepo) CapabilityOfPlugin(ctx context.Context, user identity.User, plugin string) (Capability, error) {
	return r.capability(ctx, user, plugin, true)
}
func (r *GrantsRepo) CheckGlobal(ctx context.Context, user identity.User, feature Feature, need Capability, denied string) error {
	if user.IsRoot {
		return nil
	}
	got, e := r.CapabilityOf(ctx, user, feature)
	if e != nil {
		return e
	}
	if got >= need {
		return nil
	}
	return core.Error{Kind: core.Forbidden, Detail: denied}
}
func (r *GrantsRepo) GrantsFor(ctx context.Context, user string) ([]Grant, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, "SELECT feature, capability FROM user_feature_grants WHERE user_id = ? ORDER BY feature", user)
	if e != nil {
		return nil, internal("grants_for", e)
	}
	defer rows.Close()
	out := []Grant{}
	for rows.Next() {
		var fs, cs string
		if e = rows.Scan(&fs, &cs); e != nil {
			return nil, internal("grants_for", e)
		}
		f, ok := ParseFeature(fs)
		if !ok {
			return nil, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad feature value '%s'", fs)}
		}
		c, e := parseCap(&cs)
		if e != nil {
			return nil, e
		}
		out = append(out, Grant{f, c})
	}
	if e = rows.Err(); e != nil {
		return nil, internal("grants_for", e)
	}
	return out, nil
}
func (r *GrantsRepo) PluginGrantsFor(ctx context.Context, user string) ([]PluginGrant, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, "SELECT plugin_key, capability FROM plugin_feature_grants WHERE user_id = ? ORDER BY plugin_key", user)
	if e != nil {
		return nil, internal("plugin_grants_for", e)
	}
	defer rows.Close()
	out := []PluginGrant{}
	for rows.Next() {
		var key, cs string
		if e = rows.Scan(&key, &cs); e != nil {
			return nil, internal("plugin_grants_for", e)
		}
		c, e := parseCap(&cs)
		if e != nil {
			return nil, e
		}
		out = append(out, PluginGrant{key, c})
	}
	if e = rows.Err(); e != nil {
		return nil, internal("plugin_grants_for", e)
	}
	return out, nil
}
func (r *GrantsRepo) SetGrants(ctx context.Context, user string, grants []Grant) error {
	values := make([]PluginGrant, len(grants))
	for i, g := range grants {
		values[i] = PluginGrant{string(g.Feature), g.Capability}
	}
	return r.set(ctx, user, values, false)
}
func (r *GrantsRepo) SetPluginGrants(ctx context.Context, user string, grants []PluginGrant) error {
	return r.set(ctx, user, grants, true)
}
func (r *GrantsRepo) set(ctx context.Context, user string, grants []PluginGrant, plugin bool) error {
	table, col, deleteLabel, insertLabel := "user_feature_grants", "feature", "delete grants", "insert grant"
	if plugin {
		table, col, deleteLabel, insertLabel = "plugin_feature_grants", "plugin_key", "delete plugin grants", "insert plugin grant"
	}
	e := r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE user_id = ?", user); e != nil {
			return internal(deleteLabel, e)
		}
		for _, g := range grants {
			if g.Capability == None {
				continue
			}
			if _, e := tx.ExecContext(ctx, "INSERT INTO "+table+" (user_id, "+col+", capability) VALUES (?, ?, ?)", user, g.Plugin, g.Capability.String()); e != nil {
				return internal(insertLabel, e)
			}
		}
		return nil
	})
	if e != nil {
		var typed core.Error
		if errors.As(e, &typed) {
			return e
		}
		return internal("grants transaction", e)
	}
	r.invalidator.InvalidateUser(user)
	if r.cache != nil {
		r.cache.InvalidateUser(user)
	}
	return nil
}
