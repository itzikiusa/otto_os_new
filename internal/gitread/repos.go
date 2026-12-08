// Package gitread implements Git data and worker boundaries shared by both editions.
package gitread

import (
	"context"
	"database/sql"
	"errors"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
)

type Repository struct{ db *state.Store }

func NewRepository(db *state.Store) Repository { return Repository{db: db} }

type scanner interface{ Scan(...any) error }

func databaseError(label string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + err.Error()}
}

type Repo struct {
	ID           string          `json:"id"`
	WorkspaceID  string          `json:"workspace_id"`
	Name         string          `json:"name"`
	Path         string          `json:"path"`
	RemoteURL    *string         `json:"remote_url"`
	Provider     *string         `json:"provider"`
	GitAccountID *string         `json:"git_account_id"`
	CreatedAt    chronotime.Time `json:"created_at"`
	Forge        *string         `json:"forge"`
}

const RepoColumns = "id,workspace_id,name,path,remote_url,provider,git_account_id,created_at"

func scanRepo(row scanner) (Repo, error) {
	var result Repo
	var created string
	if err := row.Scan(&result.ID, &result.WorkspaceID, &result.Name, &result.Path, &result.RemoteURL, &result.Provider, &result.GitAccountID, &created); err != nil {
		return result, databaseError("repo", err)
	}
	var err error
	result.CreatedAt, err = chronotime.ParseRFC3339(created)
	if err != nil {
		return result, databaseError("repo timestamp", err)
	}
	if result.Provider != nil && *result.Provider != "github" && *result.Provider != "bitbucket" && *result.Provider != "gitlab" {
		result.Provider = nil
	}
	return result, nil
}
func (s Repository) GetRepo(ctx context.Context, id string) (Repo, error) {
	return scanRepo(s.db.Reader.QueryRowContext(ctx, "SELECT "+RepoColumns+" FROM repos WHERE id=?", id))
}
func (s Repository) RepoByPath(ctx context.Context, path string) (*Repo, error) {
	result, err := scanRepo(s.db.Reader.QueryRowContext(ctx, "SELECT "+RepoColumns+" FROM repos WHERE path=?", path))
	var domain core.Error
	if errors.As(err, &domain) && domain.Kind == core.NotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &result, nil
}
func (s Repository) ListRepos(ctx context.Context, workspace string) ([]Repo, error) {
	return s.repos(ctx, "SELECT "+RepoColumns+" FROM repos WHERE workspace_id=? ORDER BY name", workspace)
}
func (s Repository) ListAllRepos(ctx context.Context) ([]Repo, error) {
	return s.repos(ctx, "SELECT "+RepoColumns+" FROM repos ORDER BY name")
}
func (s Repository) repos(ctx context.Context, query string, args ...any) ([]Repo, error) {
	rows, err := s.db.Reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, databaseError("repos", err)
	}
	defer rows.Close()
	result := []Repo{}
	for rows.Next() {
		repo, err := scanRepo(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, repo)
	}
	if err := rows.Err(); err != nil {
		return nil, databaseError("repos", err)
	}
	return result, nil
}
