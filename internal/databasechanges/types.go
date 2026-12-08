// Package databasechanges owns the source reviewed-change ledger and rollout.
package databasechanges

import (
	"context"
	"encoding/json"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

type Target struct {
	ConnectionID string `json:"connection_id"`
	Node         string `json:"node"`
}
type Snapshot struct {
	Target                Target `json:"target"`
	Environment           string `json:"environment"`
	PolicyRevision        int64  `json:"policy_revision"`
	ConnectionFingerprint string `json:"connection_fingerprint"`
}
type Input struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Script      string   `json:"script"`
	Targets     []Target `json:"targets"`
}
type Change struct {
	ID                    string          `json:"id"`
	AuthorID              string          `json:"author_id"`
	RealAuthorID          string          `json:"real_author_id"`
	Title                 string          `json:"title"`
	Description           string          `json:"description"`
	Script                string          `json:"script"`
	Targets               []Target        `json:"targets"`
	Revision              int64           `json:"revision"`
	Status                string          `json:"status"`
	ContentHash           string          `json:"content_hash"`
	ExecutorID            *string         `json:"executor_id"`
	Validation            json.RawMessage `json:"validation"`
	ApprovedBy            *string         `json:"approved_by"`
	ApprovedRealBy        *string         `json:"approved_real_by"`
	ApprovalHash          *string         `json:"approval_hash"`
	CancellationRequested bool            `json:"cancellation_requested"`
	CreatedAt             string          `json:"created_at"`
	UpdatedAt             string          `json:"updated_at"`
}
type Attempt struct {
	ID           string  `json:"id"`
	ChangeID     string  `json:"change_id"`
	ConnectionID string  `json:"connection_id"`
	Node         *string `json:"node"`
	State        string  `json:"state"`
	ExecutorID   string  `json:"executor_id"`
	Ordinal      int64   `json:"ordinal"`
	Summary      *string `json:"summary"`
	StartedAt    *string `json:"started_at"`
	FinishedAt   *string `json:"finished_at"`
}
type Event struct {
	ID          string          `json:"id"`
	Revision    int64           `json:"revision"`
	Action      string          `json:"action"`
	ActorID     string          `json:"actor_id"`
	RealActorID string          `json:"real_actor_id"`
	Data        json.RawMessage `json:"data"`
	CreatedAt   string          `json:"created_at"`
}
type Detail struct {
	Change   Change    `json:"change"`
	Attempts []Attempt `json:"attempts"`
	History  []Event   `json:"history"`
}
type Executor struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Username    string `json:"username"`
}
type Explorer interface {
	PreflightApprovedChange(context.Context, string, string, *string, string) error
	ChangeTargetFingerprint(context.Context, string, string, *string) (string, error)
	ExecuteApprovedChange(context.Context, string, string, string) (model.QueryResult, error)
}
type Authenticator interface {
	Authenticate(context.Context, string) (auth.Context, error)
}

func TokenGate(a auth.Context) error {
	if a.Scope != nil || a.MCPOnly || a.MCPScope != nil || a.MCPInternal {
		return core.Error{Kind: core.Forbidden, Detail: "database review requires an unrestricted interactive or API identity"}
	}
	return nil
}
func Expected(c Change, revision int64) error {
	if c.Revision != revision {
		return core.Error{Kind: core.Conflict, Detail: "change revision is stale; refresh before continuing"}
	}
	return nil
}
func Author(c Change, a auth.Context) error {
	if a.EffectiveUser.ID != c.AuthorID {
		return core.Error{Kind: core.Forbidden, Detail: "only the author can revise, validate, or submit this change"}
	}
	return nil
}
