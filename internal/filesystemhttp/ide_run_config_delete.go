package filesystemhttp

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"otto/internal/auth"
	"otto/internal/core"
)

func (h *handler) serveIDEDeleteRunConfig(w http.ResponseWriter, r *http.Request, actor auth.Context, rawID string) {
	if !auth.RootAuthority(r.Context(), actor.EffectiveUser) {
		problem(w, r, auth.RootRefusal(r.Context()))
		return
	}
	id, err := url.PathUnescape(rawID)
	if err != nil || strings.TrimSpace(id) == "" || strings.ContainsFunc(id, unicode.IsControl) {
		problem(w, r, invalid("invalid run configuration ID"))
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		queryError(w, r, "invalid IDE target query")
		return
	}
	for _, name := range []string{"kind", "root", "workspace_id", "connection_id"} {
		if len(q[name]) > 1 {
			queryError(w, r, "duplicate field `"+name+"`")
			return
		}
	}
	if kind := q.Get("kind"); (kind != "" && kind != "local") || strings.TrimSpace(q.Get("connection_id")) != "" {
		problem(w, r, invalid("only local run configurations are supported"))
		return
	}
	rawRoot := q.Get("root")
	if strings.ContainsFunc(rawRoot, unicode.IsControl) {
		problem(w, r, invalid("target root contains control characters"))
		return
	}
	ctx := r.Context()
	key := ""
	if strings.TrimSpace(rawRoot) != "" {
		project, err := h.openIDEProject(ctx, actor.EffectiveUser, rawRoot, true)
		if err != nil {
			problem(w, r, err)
			return
		}
		defer project.dir.Close()
		key = "local:" + project.path
	}
	notFound := core.Error{Kind: core.NotFound, Detail: "run config '" + id + "'"}
	store := h.o.IDEState
	err = store.WithWrite(ctx, func(tx *sql.Tx) error {
		if !store.IsExistingRelease() {
			var hasTable bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema
				WHERE type='table' AND name='ide_run_configs')`).Scan(&hasTable); err != nil {
				return err
			}
			if !hasTable {
				return notFound
			}
		}
		if key == "" {
			// The older ID-only form still needs the stored canonical project
			// gate. Resolve it in the transaction that owns the delete.
			var savedRoot string
			err := tx.QueryRowContext(ctx, `SELECT root_path FROM ide_run_configs
				WHERE id=? AND target_kind='local' AND COALESCE(connection_id,'')=''`, id).Scan(&savedRoot)
			if errors.Is(err, sql.ErrNoRows) {
				return notFound
			}
			if err != nil {
				return err
			}
			project, err := h.openIDEProject(ctx, actor.EffectiveUser, savedRoot, true)
			if err != nil {
				return err
			}
			defer project.dir.Close()
			key = "local:" + project.path
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM ide_run_configs
			WHERE id=? AND project_key=? AND target_kind='local' AND COALESCE(connection_id,'')=''`, id, key)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err == nil && count == 0 {
			return notFound
		}
		return err
	})
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{true})
}
