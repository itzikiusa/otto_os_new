package modelcatalog

import (
	"context"
	"database/sql"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
	"strings"
)

type Model struct {
	Provider  string `json:"provider"`
	ModelID   string `json:"model_id"`
	Label     string `json:"label"`
	Notes     string `json:"notes"`
	Source    string `json:"source"`
	FetchedAt string `json:"fetched_at"`
}
type Repository struct{ store *state.Store }

func NewRepository(s *state.Store) *Repository      { return &Repository{store: s} }
func (r *Repository) UsesStore(s *state.Store) bool { return r != nil && s != nil && r.store == s }
func dbError(ctx context.Context, what string, e error) error {
	if e == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return core.Error{Kind: core.Internal, Detail: what + ": " + e.Error()}
}
func (r *Repository) UpsertBatch(ctx context.Context, provider, source string, models []Pair) error {
	if len(models) == 0 {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("refusing to replace '%s' models with an empty list", provider)}
	}
	now := chronotime.Now().RFC3339()
	entered, finished := false, false
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		entered = true
		if _, e := tx.ExecContext(ctx, "DELETE FROM provider_models WHERE provider=? AND source!='manual'", provider); e != nil {
			return dbError(ctx, "clear fetched models", e)
		}
		for _, p := range models {
			if _, e := tx.ExecContext(ctx, "INSERT OR IGNORE INTO provider_models(provider,model_id,label,notes,source,fetched_at)VALUES(?,?,?,'',?,?)", provider, p.ID, p.Label, source, now); e != nil {
				return dbError(ctx, "insert model", e)
			}
		}
		finished = true
		return nil
	})
	if e == nil {
		return nil
	}
	if !entered {
		return dbError(ctx, "begin models upsert", e)
	}
	if !finished {
		return e
	}
	return dbError(ctx, "commit models upsert", e)
}
func (r *Repository) list(ctx context.Context, q string, args ...any) ([]Model, error) {
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(ctx, "list provider models", e)
	}
	defer rows.Close()
	out := []Model{}
	for rows.Next() {
		var m Model
		if e = rows.Scan(&m.Provider, &m.ModelID, &m.Label, &m.Notes, &m.Source, &m.FetchedAt); e != nil {
			return nil, dbError(ctx, "list provider models", e)
		}
		out = append(out, m)
	}
	return out, dbError(ctx, "list provider models", rows.Err())
}

const columns = "provider,model_id,label,notes,source,fetched_at"

func (r *Repository) ListAll(ctx context.Context) ([]Model, error) {
	return r.list(ctx, "SELECT "+columns+" FROM provider_models ORDER BY provider,rowid")
}
func (r *Repository) ListFor(ctx context.Context, p string) ([]Model, error) {
	return r.list(ctx, "SELECT "+columns+" FROM provider_models WHERE provider=? ORDER BY rowid", p)
}
func (r *Repository) AddManual(ctx context.Context, p, id, label, notes string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return core.Error{Kind: core.Invalid, Detail: "model id is empty"}
	}
	if strings.TrimSpace(label) == "" {
		label = id
	}
	_, e := r.store.Writer.ExecContext(ctx, "INSERT INTO provider_models(provider,model_id,label,notes,source,fetched_at)VALUES(?,?,?,?,'manual',?) ON CONFLICT(provider,model_id)DO UPDATE SET label=excluded.label,notes=excluded.notes,source='manual',fetched_at=excluded.fetched_at", p, id, label, notes, chronotime.Now().RFC3339())
	return dbError(ctx, "add manual model", e)
}
func (r *Repository) Delete(ctx context.Context, p, id string) error {
	_, e := r.store.Writer.ExecContext(ctx, "DELETE FROM provider_models WHERE provider=? AND model_id=?", p, id)
	return dbError(ctx, "delete model", e)
}
