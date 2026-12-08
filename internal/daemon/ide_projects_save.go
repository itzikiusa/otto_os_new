package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/fsidentity"
	"otto/internal/identity"
	"otto/internal/secretpaths"
	"otto/internal/state"
)

type ideProjectSaveRequest struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	PrimaryRoot string   `json:"primary_root"`
	Folders     []string `json:"folders"`
	Pinned      bool     `json:"pinned"`
}

const ideProjectUpsertSQL = `
	INSERT INTO ide_named_projects (id, owner_user_id, name, primary_root, folders_json, pinned, updated_at)
	VALUES (?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT (id) DO UPDATE SET
		owner_user_id = CASE WHEN ide_named_projects.owner_user_id = ''
			THEN excluded.owner_user_id ELSE ide_named_projects.owner_user_id END,
		name = excluded.name,
		primary_root = excluded.primary_root,
		folders_json = excluded.folders_json,
		pinned = excluded.pinned,
		updated_at = excluded.updated_at
	WHERE ? OR ide_named_projects.owner_user_id = excluded.owner_user_id
		OR (ide_named_projects.owner_user_id = '' AND ?)`

func ideProjectsSave(store *state.Store, home func() (string, bool), dataDir, logDir string, grants *access.GrantsRepo,
	projectPolicy func(context.Context, identity.User, string, *secretpaths.ProtectedSet, bool) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		user, err := ideProjectWriter(ctx, grants)
		if err != nil {
			WriteProblem(w, err)
			return
		}
		admin := user.IsRoot
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "could not read IDE project request"})
			return
		}
		var req ideProjectSaveRequest
		if err := json.Unmarshal(body, &req); err != nil {
			WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "invalid IDE project request"})
			return
		}
		project := ideSavedProject{ID: strings.TrimSpace(req.ID), Name: strings.TrimSpace(req.Name), Pinned: req.Pinned}
		if project.Name == "" {
			WriteProblem(w, core.Error{Kind: core.Invalid, Detail: "project name must not be empty"})
			return
		}

		currentHome, _ := home()
		protected := secretpaths.NewProtectedSet(secretpaths.Env{Home: currentHome, DataDir: dataDir, LogDir: logDir})
		authorize := func(path string) (string, error) {
			if currentHome != "" && (path == "~" || strings.HasPrefix(path, "~/")) {
				path = filepath.Join(currentHome, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
			}
			if !filepath.IsAbs(path) {
				return "", core.Error{Kind: core.Invalid, Detail: "target root must be an absolute local directory"}
			}
			root, err := fsidentity.Canonical(path)
			if err != nil {
				return "", core.Error{Kind: core.Invalid, Detail: "target root must be an existing local directory"}
			}
			if err := projectPolicy(ctx, user, root, protected, true); err != nil {
				return "", err
			}
			info, err := os.Stat(root)
			if err != nil || !info.IsDir() {
				return "", core.Error{Kind: core.Invalid, Detail: "target root must be an existing local directory"}
			}
			return root, nil
		}

		primary := strings.TrimSpace(req.PrimaryRoot)
		if primary == "" && len(req.Folders) != 0 {
			primary = strings.TrimSpace(req.Folders[0])
		}
		project.Folders, err = authorizedIDEProjectFolders(primary, req.Folders, authorize)
		if err != nil {
			WriteProblem(w, err)
			return
		}
		project.PrimaryRoot = project.Folders[0]
		foldersJSON, err := json.Marshal(project.Folders)
		if err != nil {
			WriteProblem(w, err)
			return
		}
		// An unmigrated file may contain the same client ID. Keep it visible to
		// the predecessor's migration before accepting a metadata write.
		if legacyIDEProjectsPending(dataDir) {
			writeJSON(w, r, http.StatusServiceUnavailable, core.Problem{
				Code: "upstream", Message: "Legacy IDE projects need to be migrated before saving",
			})
			return
		}
		if err := store.WithWrite(ctx, func(tx *sql.Tx) error {
			if project.ID == "" {
				id, err := readOwnedIDEProjectID(ctx, tx, user.ID, project)
				if err != nil {
					return err
				}
				project.ID = id
			}
			claim := false
			if !admin {
				allowed, err := canClaimLegacyIDEProject(ctx, tx, project.ID, authorize)
				if err != nil {
					return err
				}
				claim = allowed
			}
			project.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			res, err := tx.ExecContext(ctx, ideProjectUpsertSQL, project.ID, user.ID, project.Name, project.PrimaryRoot, string(foldersJSON), project.Pinned, project.UpdatedAt, admin, claim)
			if err != nil {
				return err
			}
			count, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if count == 0 {
				return forbidden("cannot overwrite a Named IDE Project owned by another user")
			}
			return nil
		}); err != nil {
			WriteProblem(w, err)
			return
		}
		writeJSON(w, r, http.StatusOK, struct {
			Project ideSavedProject `json:"project"`
		}{Project: project})
	})
}

func ideProjectWriter(ctx context.Context, grants *access.GrantsRepo) (identity.User, error) {
	actor, _ := ctx.Value(resolvedFeatureKey{}).(auth.Context)
	user := actor.EffectiveUser
	if user.ID == "" {
		return user, core.Error{Kind: core.Unauthorized}
	}
	if actor.ManagedSessionID != nil || actor.MCPSessionID != nil || actor.MCPOnly || actor.Scope != nil {
		return user, forbidden("an agent or scoped credential cannot change host projects")
	}
	user.IsRoot = auth.RootAuthority(ctx, user)
	return user, grants.CheckGlobal(ctx, user, access.Agents, access.Edit, "requires agents:edit")
}

func legacyIDEProjectsPending(dataDir string) bool {
	_, err := os.Lstat(filepath.Join(dataDir, "ide-projects.json"))
	return !errors.Is(err, os.ErrNotExist)
}

func authorizedIDEProjectFolders(primary string, candidates []string, authorize func(string) (string, error)) ([]string, error) {
	root, err := authorize(strings.TrimSpace(primary))
	if err != nil {
		return nil, err
	}
	folders := []string{root}
	for _, raw := range candidates {
		path := strings.TrimSpace(raw)
		if path == "" || path == primary {
			continue
		}
		path, err := authorize(path)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(folders, path) {
			folders = append(folders, path)
		}
	}
	return folders, nil
}

func readOwnedIDEProjectID(ctx context.Context, tx *sql.Tx, owner string, project ideSavedProject) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `
		SELECT id FROM ide_named_projects
		WHERE owner_user_id IN (?, '') AND primary_root = ? AND name = ?
		ORDER BY rowid LIMIT 1`, owner, project.PrimaryRoot, project.Name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "ideproj_" + core.NewID(), nil
	}
	return id, err
}

func canClaimLegacyIDEProject(ctx context.Context, tx *sql.Tx, id string, authorize func(string) (string, error)) (bool, error) {
	var primary, rawFolders string
	err := tx.QueryRowContext(ctx, `
		SELECT primary_root, folders_json FROM ide_named_projects WHERE id = ? AND owner_user_id = ''`, id).Scan(&primary, &rawFolders)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var folders []string
	if err := json.Unmarshal([]byte(rawFolders), &folders); err != nil {
		return false, forbidden("cannot claim a Named IDE Project with invalid saved folders")
	}
	if _, err := authorizedIDEProjectFolders(primary, folders, authorize); err != nil {
		return false, err
	}
	return true, nil
}
