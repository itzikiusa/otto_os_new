package archive

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/mcprepo"
)

// RestoreMCPProfile returns true only for the source's merged built-in branch.
// Imported defaults are switched after every row is processed, never here.
func RestoreMCPProfile(ctx context.Context, c SQL, r Row) (bool, error) {
	r["is_default"] = int64(0)
	if !truthy(r, "builtin") {
		return false, nil
	}
	id := text(r["id"])
	var locked, pristine int64
	e := c.QueryRowContext(ctx, "SELECT locked,created_at=updated_at AS pristine FROM mcp_profiles WHERE id=?", id).Scan(&locked, &pristine)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, invalid(e.Error())
	}
	if locked == 0 && pristine != 0 {
		all := int64(0)
		if truthy(r, "all_tools") {
			all = 1
		} // Source intentionally ignores a unique-name collision: local preset wins.
		_, _ = c.ExecContext(ctx, "UPDATE mcp_profiles SET name=?,description=?,all_tools=?,groups_json=?,include_tools_json=?,exclude_tools_json=?,updated_at=? WHERE id=?", text(r["name"]), text(r["description"]), all, text(r["groups_json"]), text(r["include_tools_json"]), text(r["exclude_tools_json"]), text(r["updated_at"]), id)
	}
	return true, nil
}
func RestoreDefaultProfile(ctx context.Context, tx *sql.Tx, id string) error {
	var current string
	e := tx.QueryRowContext(ctx, "SELECT id FROM mcp_profiles WHERE is_default=1").Scan(&current)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return invalid(e.Error())
	}
	var exists int
	e = tx.QueryRowContext(ctx, "SELECT 1 FROM mcp_profiles WHERE id=?", id).Scan(&exists)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return invalid(e.Error())
	}
	if exists == 1 && (current == "" || current == mcprepo.FullProfileID) && current != id {
		return mcprepo.SwitchProfileDefault(ctx, tx, id)
	}
	return nil
}
