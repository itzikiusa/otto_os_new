package memory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"

	"otto/internal/core"
)

const UndoForgetWindowSeconds int64 = 30 * 24 * 3600

type ForgetResponse struct {
	UndoToken string `json:"undo_token"`
}

func (s *Service) SetState(ctx context.Context, ws, id, state string) (Memory, error) {
	switch state {
	case "suggested", "accepted", "stale", "contradicted":
	default:
		return Memory{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("invalid state '%s'; must be one of suggested|accepted|stale|contradicted", state)}
	}
	err := s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE memories SET state=?, updated_at=? WHERE id=? AND workspace_id=?", state, s.now().RFC3339(), id, ws)
		if err != nil {
			return dbError("memory.set_state", err)
		}
		return nil
	})
	if err != nil {
		return Memory{}, err
	}
	return s.getLocal(ctx, ws, id)
}

func (s *Service) SoftForget(ctx context.Context, ws, id string) (ForgetResponse, error) {
	if _, err := s.getLocal(ctx, ws, id); err != nil {
		return ForgetResponse{}, err
	}
	seed := core.NewID() + core.NewID() + core.NewID()
	digest := sha256.Sum256([]byte(seed))
	token := hex.EncodeToString(digest[:])
	now := s.now()
	err := s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE memories SET active=0,
prev_state=CASE WHEN forgotten_at IS NULL THEN state ELSE prev_state END,
prev_active=CASE WHEN forgotten_at IS NULL THEN active ELSE prev_active END,
forgotten_at=?,undo_token=?,state='stale',updated_at=? WHERE id=? AND workspace_id=?`, now.Unix(), token, now.RFC3339(), id, ws)
		if err != nil {
			return dbError("memory.soft_forget", err)
		}
		return nil
	})
	if err != nil {
		return ForgetResponse{}, err
	}
	return ForgetResponse{UndoToken: token}, nil
}

func (s *Service) UndoForget(ctx context.Context, ws, token string) (Memory, error) {
	return s.undoForget(ctx, ws, nil, token)
}
func (s *Service) UndoForgetID(ctx context.Context, ws, id, token string) (Memory, error) {
	return s.undoForget(ctx, ws, &id, token)
}
func (s *Service) undoForget(ctx context.Context, ws string, id *string, token string) (Memory, error) {
	now := s.now()
	var restored string
	err := s.store.WithWrite(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `UPDATE memories SET
active=COALESCE(prev_active,COALESCE(prev_state,'accepted')<>'contradicted'),
state=COALESCE(prev_state,'accepted'),prev_state=NULL,prev_active=NULL,
forgotten_at=NULL,undo_token=NULL,updated_at=? WHERE undo_token=? AND workspace_id=?
AND forgotten_at IS NOT NULL AND forgotten_at>=? AND (? IS NULL OR id=?) RETURNING id`, now.RFC3339(), token, ws, now.Unix()-UndoForgetWindowSeconds, id, id).Scan(&restored)
		if errors.Is(err, sql.ErrNoRows) {
			return core.Error{Kind: core.NotFound, Detail: "undo token not found, expired or already used"}
		}
		if err != nil {
			return dbError("memory.undo_forget", err)
		}
		return nil
	})
	if err != nil {
		return Memory{}, err
	}
	return s.getLocal(ctx, ws, restored)
}
