// Package identity owns the user-account repository. Authentication credentials,
// token scopes and revocation live at a separate service boundary.
package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"strings"

	"github.com/mattn/go-sqlite3"

	"otto/internal/core"
	"otto/internal/state"
)

// User matches otto_core::domain::User. Passwords are deliberately absent.
type User struct {
	ID          string          `json:"id"`
	Username    string          `json:"username"`
	DisplayName string          `json:"display_name"`
	IsRoot      bool            `json:"is_root"`
	Disabled    bool            `json:"disabled"`
	CreatedAt   chronotime.Time `json:"created_at"`
}

// UserRecord is the private credential lookup result, not an HTTP contract.
// The password hash must never be serialized, even if a caller marshals it.
type UserRecord struct {
	User         User   `json:"user"`
	PasswordHash string `json:"-"`
}

// Repo shares the caller's explicitly selected state profile.
type Repo struct {
	store *state.Store
}

func New(store *state.Store) *Repo { return &Repo{store: store} }

func (r *Repo) Count(ctx context.Context) (int64, error) {
	var count int64
	err := r.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) AS n FROM users").Scan(&count)
	if err != nil {
		return 0, dbError("count users", err)
	}
	return count, nil
}

// Create accepts a pre-hashed password. Validation and normalization belong to
// the calling service, just as in the source repository.
func (r *Repo) Create(ctx context.Context, username, passwordHash, displayName string, isRoot bool) (User, error) {
	id := core.NewID()
	now := chronotime.Now().RFC3339()
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO users (id, username, password_hash, display_name, is_root, disabled, created_at)
			 VALUES (?, ?, ?, ?, ?, 0, ?)`,
			id, username, passwordHash, displayName, isRoot, now)
		return err
	})
	if err != nil {
		if uniqueViolation(err) {
			return User{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("username '%s' already exists", username)}
		}
		return User{}, dbError("create user", err)
	}
	return r.Get(ctx, id)
}

// CreateFirstRoot uses a single conditional INSERT. Counting first would permit
// two racing onboarding requests to both create a root account.
func (r *Repo) CreateFirstRoot(ctx context.Context, username, passwordHash, displayName string) (User, error) {
	id := core.NewID()
	now := chronotime.Now().RFC3339()
	var affected int64
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx,
			`INSERT INTO users (id, username, password_hash, display_name, is_root, disabled, created_at)
			 SELECT ?, ?, ?, ?, 1, 0, ? WHERE NOT EXISTS (SELECT 1 FROM users)`,
			id, username, passwordHash, displayName, now)
		if err != nil {
			return err
		}
		affected, err = result.RowsAffected()
		return err
	})
	if err != nil {
		if uniqueViolation(err) {
			return User{}, core.Error{Kind: core.Conflict, Detail: "already onboarded"}
		}
		return User{}, dbError("create root user", err)
	}
	if affected == 0 {
		return User{}, core.Error{Kind: core.Conflict, Detail: "already onboarded"}
	}
	return r.Get(ctx, id)
}

const userColumns = "id, username, display_name, is_root, disabled, created_at"

func (r *Repo) Get(ctx context.Context, id string) (User, error) {
	return scanUser(r.store.Reader.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE id = ?", id), "user")
}

func (r *Repo) GetByUsername(ctx context.Context, username string) (UserRecord, error) {
	row := r.store.Reader.QueryRowContext(ctx, "SELECT "+userColumns+", password_hash FROM users WHERE username = ?", username)
	var record UserRecord
	var root, disabled int64
	var created string
	if err := row.Scan(&record.User.ID, &record.User.Username, &record.User.DisplayName, &root, &disabled, &created, &record.PasswordHash); err != nil {
		return UserRecord{}, dbError("user", err)
	}
	var err error
	record.User.CreatedAt, err = parseTimestamp(created)
	if err != nil {
		return UserRecord{}, err
	}
	record.User.IsRoot, record.User.Disabled = root != 0, disabled != 0
	return record, nil
}

func (r *Repo) List(ctx context.Context) ([]User, error) {
	rows, err := r.store.Reader.QueryContext(ctx, "SELECT "+userColumns+" FROM users ORDER BY created_at")
	if err != nil {
		return nil, dbError("users", err)
	}
	defer rows.Close()
	users := make([]User, 0)
	for rows.Next() {
		user, err := scanUser(rows, "users")
		if err != nil {
			return nil, err
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, dbError("users", err)
	}
	return users, nil
}

// Update preserves omitted fields and applies every supplied change in one
// statement. Credential revocation and root-account protections are the calling
// service's responsibility; this repository does not silently perform them.
func (r *Repo) Update(ctx context.Context, id string, displayName, passwordHash *string, disabled *bool) (User, error) {
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`UPDATE users SET display_name = COALESCE(?, display_name),
			 password_hash = COALESCE(?, password_hash), disabled = COALESCE(?, disabled)
			 WHERE id = ?`, displayName, passwordHash, disabled, id)
		return err
	})
	if err != nil {
		return User{}, dbError("update user", err)
	}
	return r.Get(ctx, id)
}

type rowScanner interface{ Scan(...any) error }

func scanUser(row rowScanner, operation string) (User, error) {
	var user User
	var root, disabled int64
	var created string
	if err := row.Scan(&user.ID, &user.Username, &user.DisplayName, &root, &disabled, &created); err != nil {
		return User{}, dbError(operation, err)
	}
	var err error
	user.CreatedAt, err = parseTimestamp(created)
	if err != nil {
		return User{}, err
	}
	user.IsRoot, user.Disabled = root != 0, disabled != 0
	return user, nil
}

func parseTimestamp(value string) (chronotime.Time, error) {
	parsed, err := chronotime.ParseRFC3339(value)
	if err != nil {
		return chronotime.Time{}, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", value, err)}
	}
	return parsed, nil
}

func dbError(operation string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: operation}
	}
	return core.Error{Kind: core.Internal, Detail: operation + ": " + err.Error()}
}

func uniqueViolation(err error) bool {
	var sqliteError sqlite3.Error
	return errors.As(err, &sqliteError) && strings.Contains(sqliteError.Error(), "UNIQUE")
}
