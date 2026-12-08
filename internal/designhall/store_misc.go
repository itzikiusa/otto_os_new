package designhall

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"otto/internal/settings"
	"otto/internal/state"
)

func (s *Store) Pool() *state.Store { return s.pool }
func (s *Store) StoryLabel(ctx context.Context, id string) (*string, error) {
	var key, title string
	e := s.pool.Reader.QueryRowContext(ctx, `SELECT source_key,title FROM product_stories WHERE id=?`, id).Scan(&key, &title)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, databaseError("design.story.label", e)
	}
	label := key + " " + title
	return &label, nil
}
func (s *Store) StoryWorkspace(ctx context.Context, id string) (*string, error) {
	var ws string
	e := s.pool.Reader.QueryRowContext(ctx, `SELECT workspace_id FROM product_stories WHERE id=?`, id).Scan(&ws)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, databaseError("design.story.workspace", e)
	}
	return &ws, nil
}

const AutoTidySetting = "design.auto_tidy"

func (s *Store) AutoTidy(ctx context.Context) (bool, error) {
	raw, e := settings.New(s.pool).Get(ctx, AutoTidySetting)
	if e != nil {
		return false, e
	}
	if len(raw) == 0 {
		return false, nil
	}
	var on bool
	if json.Unmarshal(raw, &on) != nil {
		return false, nil
	}
	return on, nil
}
func (s *Store) SetAutoTidy(ctx context.Context, on bool) error {
	raw := json.RawMessage(`false`)
	if on {
		raw = json.RawMessage(`true`)
	}
	return settings.New(s.pool).Put(ctx, AutoTidySetting, raw)
}
