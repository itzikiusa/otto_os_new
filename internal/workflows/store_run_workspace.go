package workflows

import "context"

// RunWorkspaceID avoids loading nodes_json just to scope a module-native node.
func (s *Store) RunWorkspaceID(ctx context.Context, id string) (string, error) {
	var workspace string
	e := s.db.Reader.QueryRowContext(ctx, "SELECT workspace_id FROM workflow_runs WHERE id=?", id).Scan(&workspace)
	return workspace, dbError("workflow run workspace", e)
}
