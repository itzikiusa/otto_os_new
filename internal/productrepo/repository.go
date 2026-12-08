package productrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
)

type Repository struct{ store *state.Store }

func New(store *state.Store) *Repository { return &Repository{store} }
func (r *Repository) UsesStore(store *state.Store) bool {
	return r != nil && store != nil && r.store == store
}
func dbError(label string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + err.Error()}
}
func timestamp(raw string) (chronotime.Time, error) {
	v, e := chronotime.ParseRFC3339(raw)
	if e != nil {
		return v, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %s", raw, e)}
	}
	return v, nil
}
func (r *Repository) GetStory(ctx context.Context, id string) (ProductStory, error) {
	var s ProductStory
	var watch int64
	var tags *string
	var created, updated string
	err := r.store.Reader.QueryRowContext(ctx, `SELECT id,workspace_id,source_kind,account_id,source_key,title,url,issue_type,stage,cwd,watch_enabled,watch_cadence_min,watch_cursor,confluence_tests_page_id,confluence_tests_url,tags,parent_id,tree_kind,folder,created_by,created_at,updated_at FROM product_stories WHERE id=?`, id).Scan(&s.ID, &s.WorkspaceID, &s.SourceKind, &s.AccountID, &s.SourceKey, &s.Title, &s.URL, &s.IssueType, &s.Stage, &s.CWD, &watch, &s.WatchCadenceMin, &s.WatchCursor, &s.ConfluenceTestsPageID, &s.ConfluenceTestsURL, &tags, &s.ParentID, &s.TreeKind, &s.Folder, &s.CreatedBy, &created, &updated)
	if err != nil {
		return s, dbError("get story", err)
	}
	s.WatchEnabled = watch != 0
	if tags != nil {
		s.Tags = *tags
	}
	s.CreatedAt, err = timestamp(created)
	if err != nil {
		return s, err
	}
	s.UpdatedAt, err = timestamp(updated)
	return s, err
}
func (r *Repository) GetTestcaseRun(ctx context.Context, id string) (ProductTestcaseRun, error) {
	var run ProductTestcaseRun
	var created string
	err := r.store.Reader.QueryRowContext(ctx, `SELECT id,story_id,status,confluence_page_id,confluence_url,created_by,created_at FROM product_testcase_runs WHERE id=?`, id).Scan(&run.ID, &run.StoryID, &run.Status, &run.ConfluencePageID, &run.ConfluenceURL, &run.CreatedBy, &created)
	if err != nil {
		return run, dbError("get testcase run", err)
	}
	run.CreatedAt, err = timestamp(created)
	return run, err
}
func (r *Repository) ListTestcases(ctx context.Context, id string) ([]ProductTestcase, error) {
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT id,run_id,story_id,title,category,priority,steps_json,status,review_note,order_idx,created_at,updated_at FROM product_testcases WHERE run_id=? ORDER BY order_idx,created_at`, id)
	if err != nil {
		return nil, dbError("list testcases", err)
	}
	defer rows.Close()
	result := []ProductTestcase{}
	for rows.Next() {
		var v ProductTestcase
		var created, updated string
		if err = rows.Scan(&v.ID, &v.RunID, &v.StoryID, &v.Title, &v.Category, &v.Priority, &v.StepsJSON, &v.Status, &v.ReviewNote, &v.OrderIdx, &created, &updated); err != nil {
			return nil, dbError("list testcases", err)
		}
		v.CreatedAt, err = timestamp(created)
		if err != nil {
			return nil, err
		}
		v.UpdatedAt, err = timestamp(updated)
		if err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	if err = rows.Err(); err != nil {
		return nil, dbError("list testcases", err)
	}
	return result, nil
}
