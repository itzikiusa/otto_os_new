package threadflows

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
)

type AuthorizePresetWrite func(context.Context, *string) error

func mutationError(err error) error {
	if err == nil {
		return nil
	}
	var domain core.Error
	if errors.As(err, &domain) {
		return err
	}
	return core.Error{Kind: core.Internal, Detail: "thread flow presets: " + err.Error()}
}

func CreatePreset(ctx context.Context, store *state.Store, actor string, change PresetChange, authorize AuthorizePresetWrite) (Preset, error) {
	var out Preset
	err := store.WithWrite(ctx, func(tx *sql.Tx) error {
		if err := authorize(ctx, change.WorkspaceID); err != nil {
			return err
		}
		now := chronotime.Now()
		config, err := decodePresetConfig(change.Config)
		if err != nil {
			return err
		}
		row := presetRow{Preset: Preset{ID: core.NewID(), WorkspaceID: change.WorkspaceID, Config: config,
			Category: "custom", Icon: "split", CreatedAt: now, UpdatedAt: now}, creator: &actor}
		row.applyFields(change)
		if err := checkShortcut(ctx, tx, row.Preset); err != nil {
			return err
		}
		out = row.Preset
		return writePreset(ctx, tx, row, row.ID)
	})
	return out, mutationError(err)
}

func UpdatePreset(ctx context.Context, store *state.Store, actor, id string, change PresetChange, authorize AuthorizePresetWrite) (Preset, error) {
	var out Preset
	err := store.WithWrite(ctx, func(tx *sql.Tx) error {
		row, err := presetForWrite(ctx, tx, id, change.WorkspaceID, authorize)
		if err != nil {
			return err
		}
		if !row.Builtin && change.WorkspaceID != nil && !sameWorkspace(row.WorkspaceID, change.WorkspaceID) {
			return invalid("workspace_id does not match the custom preset's workspace")
		}
		row.applyFields(change)
		if err := row.applyConfig(change.Config); err != nil {
			return err
		}
		row.UpdatedAt = chronotime.Now()
		if row.Builtin && !sameWorkspace(row.WorkspaceID, change.WorkspaceID) {
			row.WorkspaceID = change.WorkspaceID
			row.CreatedAt = row.UpdatedAt
			row.creator = &actor
		}
		if err := checkShortcut(ctx, tx, row.Preset); err != nil {
			return err
		}
		out = row.Preset
		storageID := row.ID
		if row.Builtin && row.WorkspaceID != nil {
			storageID = row.ID + "@" + *row.WorkspaceID
		}
		return writePreset(ctx, tx, row, storageID)
	})
	return out, mutationError(err)
}

func DeletePreset(ctx context.Context, store *state.Store, id string, workspace *string, authorize AuthorizePresetWrite) (bool, error) {
	reset := false
	err := store.WithWrite(ctx, func(tx *sql.Tx) error {
		row, err := presetForWrite(ctx, tx, id, workspace, authorize)
		if err != nil {
			return err
		}
		reset = row.Builtin
		if !reset {
			_, err := tx.ExecContext(ctx, "DELETE FROM thread_flow_presets WHERE id=?", row.ID)
			return err
		}
		if workspace != nil {
			_, err := tx.ExecContext(ctx, "DELETE FROM thread_flow_presets WHERE id=?", row.ID+"@"+*workspace)
			return err
		}
		factory, err := factoryPresets()
		if err != nil {
			return err
		}
		for _, original := range factory {
			if original.ID == row.ID {
				return writePreset(ctx, tx, presetRow{Preset: original}, row.ID)
			}
		}
		return core.Error{Kind: core.NotFound, Detail: "factory preset"}
	})
	return reset, mutationError(err)
}

func presetForWrite(ctx context.Context, tx *sql.Tx, id string, workspace *string, authorize AuthorizePresetWrite) (presetRow, error) {
	factory, err := factoryPresets()
	if err != nil {
		return presetRow{}, err
	}
	for _, original := range factory {
		if original.ID != id {
			continue
		}
		if err := authorize(ctx, workspace); err != nil {
			return presetRow{}, err
		}
		rows, err := listPresets(ctx, tx, workspace)
		if err != nil {
			return presetRow{}, err
		}
		for _, row := range rows {
			if row.ID == id {
				return row, nil
			}
		}
		return presetRow{}, core.Error{Kind: core.NotFound, Detail: "thread flow preset " + id}
	}

	record, err := scanPreset(tx.QueryRowContext(ctx, "SELECT "+presetColumns+" FROM thread_flow_presets WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) || err == nil && record.row.Builtin {
		return presetRow{}, core.Error{Kind: core.NotFound, Detail: "preset"}
	}
	if err != nil {
		return presetRow{}, err
	}
	if err := authorize(ctx, record.row.WorkspaceID); err != nil {
		return presetRow{}, err
	}
	return record.decode()
}

func (row *presetRow) applyFields(change PresetChange) {
	if change.Name != nil {
		row.Name = *change.Name
	}
	if change.Description != nil {
		row.Description = *change.Description
	}
	if change.Category != nil {
		row.Category = *change.Category
	}
	if change.Icon != nil {
		row.Icon = *change.Icon
	}
	if change.HasShortcut {
		row.Shortcut = change.Shortcut
	}
}

func (row *presetRow) applyConfig(raw json.RawMessage) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	if raw[0] != '{' {
		return invalid("config override must be an object")
	}
	base, err := json.Marshal(row.Config)
	if err != nil {
		return err
	}
	config, err := mergeConfig(base, raw)
	if err != nil {
		return err
	}
	row.Config, err = decodePresetConfig(config)
	return err
}

func mergeConfig(old, patch json.RawMessage) (json.RawMessage, error) {
	old, patch = bytes.TrimSpace(old), bytes.TrimSpace(patch)
	if len(old) == 0 || old[0] != '{' || len(patch) == 0 || patch[0] != '{' {
		return patch, nil
	}
	var base, overlay map[string]json.RawMessage
	if err := json.Unmarshal(old, &base); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(patch, &overlay); err != nil {
		return nil, err
	}
	for key, value := range overlay {
		next, err := mergeConfig(base[key], value)
		if err != nil {
			return nil, err
		}
		base[key] = next
	}
	return json.Marshal(base)
}

func sameWorkspace(left, right *string) bool {
	return left == nil && right == nil || left != nil && right != nil && *left == *right
}

func checkShortcut(ctx context.Context, tx *sql.Tx, row Preset) error {
	if err := validatePreset(row); err != nil {
		return err
	}
	if row.Shortcut == nil {
		return nil
	}
	rows, err := listPresets(ctx, tx, row.WorkspaceID)
	if err != nil {
		return err
	}
	for _, other := range rows {
		if other.ID != row.ID && other.Shortcut != nil && strings.EqualFold(*other.Shortcut, *row.Shortcut) {
			return core.Error{Kind: core.Conflict, Detail: "shortcut '" + *row.Shortcut + "' is already assigned"}
		}
	}
	return nil
}

func writePreset(ctx context.Context, tx *sql.Tx, row presetRow, storageID string) error {
	config, err := json.Marshal(row.Config)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO thread_flow_presets(`+presetColumns+`)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET workspace_id=excluded.workspace_id,name=excluded.name,
			description=excluded.description,category=excluded.category,icon=excluded.icon,shortcut=excluded.shortcut,
			builtin=excluded.builtin,config_json=excluded.config_json,created_by=excluded.created_by,
			created_at=excluded.created_at,updated_at=excluded.updated_at`,
		storageID, row.WorkspaceID, row.Name, row.Description, row.Category, row.Icon, row.Shortcut,
		row.Builtin, string(config), row.creator, row.CreatedAt.RFC3339(), row.UpdatedAt.RFC3339())
	return err
}
