package gitservice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/gitread"
	"otto/internal/state"
	"path/filepath"
	"strings"
)

type Account struct {
	ID             string           `json:"id"`
	UserID         string           `json:"user_id"`
	Provider       string           `json:"provider"`
	Label          string           `json:"label"`
	Username       string           `json:"username"`
	TokenRef       string           `json:"token_ref"`
	APIBaseURL     *string          `json:"api_base_url"`
	Namespace      *string          `json:"namespace"`
	TokenExpiresAt *chronotime.Time `json:"token_expires_at"`
	CreatedAt      chronotime.Time  `json:"created_at"`
}

func (a Account) OwnerID() string { return a.UserID }

type Repo = gitread.Repo
type NewAccount struct {
	UserID, Provider, Label, Username, TokenRef string
	APIBaseURL, Namespace                       *string
	TokenExpiresAt                              *chronotime.Time
}
type NewRepo struct {
	WorkspaceID, Name, Path           string
	RemoteURL, Provider, GitAccountID *string
}
type Store struct{ state *state.Store }

func NewStore(database *state.Store) *Store { return &Store{state: database} }
func databaseError(label string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + err.Error()}
}

type scanner interface{ Scan(...any) error }

const accountColumns = "id,user_id,provider,label,username,token_ref,api_base_url,namespace,token_expires_at,created_at"

func scanAccount(row scanner) (Account, error) {
	var result Account
	var expiry *string
	var created string
	err := row.Scan(&result.ID, &result.UserID, &result.Provider, &result.Label, &result.Username, &result.TokenRef, &result.APIBaseURL, &result.Namespace, &expiry, &created)
	if err != nil {
		return result, databaseError("git account", err)
	}
	switch result.Provider {
	case "github", "bitbucket", "gitlab":
	default:
		return result, core.Error{Kind: core.Internal, Detail: "bad provider"}
	}
	result.CreatedAt, err = chronotime.ParseRFC3339(created)
	if err != nil {
		return result, databaseError("git account timestamp", err)
	}
	if expiry != nil {
		value, err := chronotime.ParseRFC3339(*expiry)
		if err != nil {
			return result, databaseError("git account token expiry", err)
		}
		result.TokenExpiresAt = &value
	}
	return result, nil
}
func (s *Store) CreateAccount(ctx context.Context, value NewAccount) (Account, error) {
	id := core.NewID()
	now := chronotime.Now().RFC3339()
	err := s.state.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO git_accounts ("+accountColumns+") VALUES (?,?,?,?,?,?,?,?,?,?)", id, value.UserID, value.Provider, value.Label, value.Username, value.TokenRef, value.APIBaseURL, value.Namespace, optionalTimestamp(value.TokenExpiresAt), now)
		return err
	})
	if err != nil {
		return Account{}, databaseError("create git account", err)
	}
	return s.GetAccount(ctx, id)
}
func optionalTimestamp(value *chronotime.Time) any {
	if value == nil {
		return nil
	}
	return value.RFC3339()
}
func (s *Store) GetAccount(ctx context.Context, id string) (Account, error) {
	return scanAccount(s.state.Reader.QueryRowContext(ctx, "SELECT "+accountColumns+" FROM git_accounts WHERE id=?", id))
}
func (s *Store) ListAccounts(ctx context.Context, user string) ([]Account, error) {
	return s.accounts(ctx, "SELECT "+accountColumns+" FROM git_accounts WHERE user_id=? ORDER BY created_at", user)
}
func (s *Store) ListAllAccounts(ctx context.Context) ([]Account, error) {
	return s.accounts(ctx, "SELECT "+accountColumns+" FROM git_accounts ORDER BY created_at")
}
func (s *Store) accounts(ctx context.Context, query string, args ...any) ([]Account, error) {
	rows, err := s.state.Reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, databaseError("git accounts", err)
	}
	defer rows.Close()
	result := []Account{}
	for rows.Next() {
		account, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, account)
	}
	if err := rows.Err(); err != nil {
		return nil, databaseError("git accounts", err)
	}
	return result, nil
}
func (s *Store) DeleteAccount(ctx context.Context, id string) error {
	err := s.state.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM git_accounts WHERE id=?", id)
		return err
	})
	if err != nil {
		return databaseError("delete git account", err)
	}
	return nil
}
func (s *Store) UpdateAccount(ctx context.Context, value Account) (Account, error) {
	err := s.state.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE git_accounts SET label=?,username=?,token_ref=?,namespace=?,api_base_url=?,token_expires_at=? WHERE id=?", value.Label, value.Username, value.TokenRef, value.Namespace, value.APIBaseURL, optionalTimestamp(value.TokenExpiresAt), value.ID)
		return err
	})
	if err != nil {
		return Account{}, databaseError("update git account", err)
	}
	return s.GetAccount(ctx, value.ID)
}
func (s *Store) SetTokenExpiry(ctx context.Context, id string, expiry *chronotime.Time) error {
	err := s.state.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE git_accounts SET token_expires_at=? WHERE id=?", optionalTimestamp(expiry), id)
		return err
	})
	if err != nil {
		return databaseError("set git account token expiry", err)
	}
	return nil
}

func NormalizeRepoPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = home + strings.TrimPrefix(path, "~")
		}
	}
	if canonical, err := filepath.EvalSymlinks(path); err == nil {
		if absolute, err := filepath.Abs(canonical); err == nil {
			path = absolute
		} else {
			path = canonical
		}
	}
	path = strings.TrimRight(path, "/")
	if path == "" {
		path = "/"
	}
	return path
}
func (s *Store) CreateRepo(ctx context.Context, value NewRepo) (Repo, error) {
	path := NormalizeRepoPath(value.Path)
	if existing, err := s.RepoByPath(ctx, path); err != nil {
		return Repo{}, err
	} else if existing != nil {
		return *existing, nil
	}
	id := core.NewID()
	err := s.state.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO repos ("+gitread.RepoColumns+") VALUES (?,?,?,?,?,?,?,?)", id, value.WorkspaceID, value.Name, path, value.RemoteURL, value.Provider, value.GitAccountID, chronotime.Now().RFC3339())
		return err
	})
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed: repos.path") {
			existing, lookupErr := s.RepoByPath(ctx, path)
			if lookupErr != nil {
				return Repo{}, lookupErr
			}
			if existing != nil {
				return *existing, nil
			}
			return Repo{}, core.Error{Kind: core.Internal, Detail: "repo vanished after unique-path race"}
		}
		return Repo{}, databaseError("create repo", err)
	}
	return s.GetRepo(ctx, id)
}
func (s *Store) GetRepo(ctx context.Context, id string) (Repo, error) {
	return gitread.NewRepository(s.state).GetRepo(ctx, id)
}
func (s *Store) RepoByPath(ctx context.Context, path string) (*Repo, error) {
	return gitread.NewRepository(s.state).RepoByPath(ctx, path)
}
func (s *Store) ListRepos(ctx context.Context, workspace string) ([]Repo, error) {
	return gitread.NewRepository(s.state).ListRepos(ctx, workspace)
}
func (s *Store) ListAllRepos(ctx context.Context) ([]Repo, error) {
	return gitread.NewRepository(s.state).ListAllRepos(ctx)
}
func (s *Store) SetRepoAccount(ctx context.Context, id string, account *string) (Repo, error) {
	err := s.state.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE repos SET git_account_id=? WHERE id=?", account, id)
		return err
	})
	if err != nil {
		return Repo{}, databaseError("set repo git account", err)
	}
	return s.GetRepo(ctx, id)
}
func (s *Store) RefreshBinding(ctx context.Context, expected Repo, remote, provider *string, keepAccount bool) (Repo, error) {
	var account *string
	if keepAccount {
		account = expected.GitAccountID
	}
	err := s.state.WithWrite(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE repos SET remote_url=?,provider=?,git_account_id=? WHERE id=? AND remote_url IS ? AND git_account_id IS ?", remote, provider, account, expected.ID, expected.RemoteURL, expected.GitAccountID)
		if err != nil {
			return databaseError("refresh repo binding", err)
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			return core.Error{Kind: core.Conflict, Detail: "repository account or remote changed; refresh and retry"}
		}
		return nil
	})
	if err != nil {
		return Repo{}, err
	}
	return s.GetRepo(ctx, expected.ID)
}
func (s *Store) DeleteRepo(ctx context.Context, id string) error {
	err := s.state.WithWrite(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM pr_reviews WHERE repo_id=?", id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM repos WHERE id=?", id)
		return err
	})
	if err != nil {
		return databaseError("delete repo", err)
	}
	return nil
}
func (s *Store) CleanupBase(ctx context.Context, id string) *string {
	var raw string
	if err := s.state.Reader.QueryRowContext(ctx, "SELECT value_json FROM settings WHERE key=?", "cleanup_base:"+id).Scan(&raw); err != nil {
		return nil
	}
	var result string
	if json.Unmarshal([]byte(raw), &result) != nil || result == "" {
		return nil
	}
	return &result
}
func (s *Store) SetCleanupBase(ctx context.Context, id string, base *string) error {
	return s.state.WithWrite(ctx, func(tx *sql.Tx) error {
		if base == nil || strings.TrimSpace(*base) == "" {
			_, err := tx.ExecContext(ctx, "DELETE FROM settings WHERE key=?", "cleanup_base:"+id)
			return err
		}
		raw, _ := json.Marshal(strings.TrimSpace(*base))
		_, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value_json) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json", "cleanup_base:"+id, string(raw))
		return err
	})
}
func (s *Store) WorktreeSetup(ctx context.Context, mainPath string) (string, string, bool) {
	var raw string
	if err := s.state.Reader.QueryRowContext(ctx, "SELECT value_json FROM settings WHERE key=?", WorktreeSetupKey).Scan(&raw); err != nil {
		return "", "", false
	}
	var all map[string]struct {
		Name    string `json:"name"`
		Command string `json:"command"`
	}
	if json.Unmarshal([]byte(raw), &all) != nil {
		return "", "", false
	}
	entry, ok := all[mainPath]
	if !ok {
		return "", "", false
	}
	cmd := strings.TrimSpace(entry.Command)
	if cmd == "" {
		return "", "", false
	}
	name := strings.TrimSpace(entry.Name)
	if name == "" {
		name = cmd
	}
	return name, cmd, true
}
func (s *Store) SetWorktreeSetup(ctx context.Context, mainPath, name, command string) error {
	return s.state.WithWrite(ctx, func(tx *sql.Tx) error {
		all := map[string]map[string]string{}
		var raw string
		if err := tx.QueryRowContext(ctx, "SELECT value_json FROM settings WHERE key=?", WorktreeSetupKey).Scan(&raw); err == nil {
			_ = json.Unmarshal([]byte(raw), &all)
		}
		all[mainPath] = map[string]string{"name": name, "command": command}
		encoded, _ := json.Marshal(all)
		_, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value_json) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json", WorktreeSetupKey, string(encoded))
		return err
	})
}
