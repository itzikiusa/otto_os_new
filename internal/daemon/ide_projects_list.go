package daemon

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/filesystemhttp"
	"otto/internal/secretpaths"
	"otto/internal/state"
)

type ideSavedProject struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	PrimaryRoot string   `json:"primary_root"`
	Folders     []string `json:"folders"`
	Pinned      bool     `json:"pinned"`
	UpdatedAt   string   `json:"updated_at"`
}

func ideProjectsList(store *state.Store, home func() (string, bool), dataDir, logDir string, repos filesystemhttp.WorkspaceRepoPathLister, scratches *filesystemhttp.Scratches) http.Handler {
	projectPolicy := scratches.ProjectPolicy(filesystemhttp.NewIDEProjectPolicy(store, repos))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		actor, _ := ctx.Value(resolvedFeatureKey{}).(auth.Context)
		user := actor.EffectiveUser
		if user.ID == "" {
			WriteProblem(w, core.Error{Kind: core.Unauthorized})
			return
		}
		if actor.ManagedSessionID != nil || actor.MCPSessionID != nil {
			WriteProblem(w, forbidden("an agent session credential cannot list host projects"))
			return
		}
		admin := auth.RootAuthority(ctx, user)
		rows, err := store.Reader.QueryContext(ctx, `
			SELECT id, owner_user_id, name, primary_root, folders_json, pinned <> 0, updated_at
			FROM ide_named_projects
			WHERE ? OR owner_user_id IN (?, '')
			ORDER BY pinned <> 0 DESC, rowid`, admin, user.ID)
		if err != nil {
			WriteProblem(w, err)
			return
		}
		defer rows.Close()
		currentHome, _ := home()
		protected := secretpaths.NewProtectedSet(secretpaths.Env{Home: currentHome, DataDir: dataDir, LogDir: logDir})
		normalize := func(raw string) string {
			path := strings.TrimSpace(raw)
			if currentHome != "" && (path == "~" || strings.HasPrefix(path, "~/")) {
				path = filepath.Join(currentHome, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
			}
			if full, err := filepath.EvalSymlinks(path); err == nil {
				path = full
			}
			if path != "/" {
				path = strings.TrimRight(path, "/")
			}
			return path
		}
		visible := func(path string) bool {
			if _, allowed := scratches.RootAccess(user, path); !allowed {
				return false
			}
			return admin || (!protected.InProtectedDir(path) && !protected.IsDeniedDir(path) && !protected.IsDeniedFile(path))
		}
		type row struct {
			project     ideSavedProject
			owner       string
			foldersJSON string
		}
		var savedRows []row
		for rows.Next() {
			var saved row
			project := &saved.project
			if err := rows.Scan(&project.ID, &saved.owner, &project.Name, &project.PrimaryRoot, &saved.foldersJSON, &project.Pinned, &project.UpdatedAt); err != nil {
				WriteProblem(w, err)
				return
			}
			savedRows = append(savedRows, saved)
		}
		if err := rows.Err(); err != nil {
			WriteProblem(w, err)
			return
		}
		if len(savedRows) == 0 {
			// Older Rust builds migrated their pre-SQLite JSON on first read.
			// Keep the client's existing fallback until that migration has run.
			if _, err := os.Lstat(filepath.Join(dataDir, "ide-projects.json")); !errors.Is(err, os.ErrNotExist) {
				writeJSON(w, r, http.StatusServiceUnavailable, core.Problem{
					Code: "upstream", Message: "Legacy IDE projects need to be migrated before listing",
				})
				return
			}
		}
		// Release the reader before legacy project policy consults workspace membership.
		if err := rows.Close(); err != nil {
			WriteProblem(w, err)
			return
		}
		projects := []ideSavedProject{}
		for _, saved := range savedRows {
			project := saved.project
			project.PrimaryRoot = normalize(project.PrimaryRoot)
			if !visible(project.PrimaryRoot) {
				continue
			}
			var folders []string
			if err := json.Unmarshal([]byte(saved.foldersJSON), &folders); err != nil {
				folders = nil
			}
			for _, raw := range folders {
				path := normalize(raw)
				if path != "" && visible(path) && !slices.Contains(project.Folders, path) {
					project.Folders = append(project.Folders, path)
				}
			}
			if !slices.Contains(project.Folders, project.PrimaryRoot) {
				project.Folders = append([]string{project.PrimaryRoot}, project.Folders...)
			}
			if saved.owner == "" && !admin && slices.ContainsFunc(project.Folders, func(path string) bool {
				return !filepath.IsAbs(path) || projectPolicy(ctx, user, path, protected, false) != nil
			}) {
				continue
			}
			projects = append(projects, project)
		}
		writeJSON(w, r, http.StatusOK, struct {
			Projects []ideSavedProject `json:"projects"`
		}{projects})
	})
}
