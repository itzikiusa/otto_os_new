package daemon

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/fsidentity"
	"otto/internal/identity"
	"otto/internal/secretpaths"
	"otto/internal/state"
)

const ideProjectDeleteSQL = `
	DELETE FROM ide_named_projects
	WHERE id = ? AND (? OR owner_user_id = ? OR (owner_user_id = '' AND ?))`

func ideProjectsDelete(store *state.Store, home func() (string, bool), dataDir, logDir string, grants *access.GrantsRepo,
	projectPolicy func(context.Context, identity.User, string, *secretpaths.ProtectedSet, bool) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		user, err := ideProjectWriter(ctx, grants)
		if err != nil {
			WriteProblem(w, err)
			return
		}
		path := r.URL.EscapedPath()
		raw, ok := strings.CutPrefix(path, "/api/v1/ide/projects/")
		id, err := url.PathUnescape(raw)
		if err != nil {
			WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "invalid IDE project id"})
			return
		}
		id = strings.TrimSpace(id)
		// The predecessor reserves /projects/folders for detaching a folder.
		if !ok || id == "" || id == "folders" || strings.Contains(raw, "/") {
			writeJSON(w, r, http.StatusNotFound, core.Problem{Code: "not_found", Message: "no such route: " + path})
			return
		}
		if legacyIDEProjectsPending(dataDir) {
			writeJSON(w, r, http.StatusServiceUnavailable, core.Problem{
				Code: "upstream", Message: "Legacy IDE projects need to be migrated before deleting",
			})
			return
		}

		admin := user.IsRoot
		denied := forbidden("cannot delete a Named IDE Project owned by another user")
		if err := store.WithWrite(ctx, func(tx *sql.Tx) error {
			legacy := false
			if !admin {
				currentHome, _ := home()
				protected := secretpaths.NewProtectedSet(secretpaths.Env{Home: currentHome, DataDir: dataDir, LogDir: logDir})
				authorize := func(path string) (string, error) {
					if currentHome != "" && (path == "~" || strings.HasPrefix(path, "~/")) {
						path = filepath.Join(currentHome, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
					}
					if !filepath.IsAbs(path) {
						return "", denied
					}
					root, err := fsidentity.Canonical(path)
					if errors.Is(err, os.ErrNotExist) {
						if prospective := secretpaths.CanonicalizeProspective(path); prospective != nil {
							root, err = *prospective, nil
						}
					}
					if err != nil {
						return "", denied
					}
					return root, projectPolicy(ctx, user, root, protected, true)
				}
				allowed, err := canClaimLegacyIDEProject(ctx, tx, id, authorize)
				if err != nil {
					var problem core.Error
					if errors.As(err, &problem) && (problem.Kind == core.Forbidden || problem.Kind == core.Invalid) {
						return denied
					}
					return err
				}
				legacy = allowed
			}
			result, err := tx.ExecContext(ctx, ideProjectDeleteSQL, id, admin, user.ID, legacy)
			if err != nil {
				return err
			}
			deleted, err := result.RowsAffected()
			if err != nil || deleted != 0 {
				return err
			}
			var exists bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM ide_named_projects WHERE id = ?)", id).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return denied
			}
			return nil
		}); err != nil {
			WriteProblem(w, err)
			return
		}
		writeJSON(w, r, http.StatusOK, struct {
			OK bool `json:"ok"`
		}{OK: true})
	})
}
