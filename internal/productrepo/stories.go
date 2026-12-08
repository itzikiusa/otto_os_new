package productrepo

import (
	"context"
	"database/sql"

	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/workspaces"
)

// Nullable patch fields use **string: nil keeps, pointer-to-nil clears.
type NewStory struct {
	WorkspaceID, SourceKind, AccountID, SourceKey, Title, URL string
	IssueType                                                 *string
	Stage                                                     string
	CWD, ParentID                                             *string
	TreeKind, Folder, CreatedBy                               string
}
type StoryPatch struct {
	Title, URL                                *string
	IssueType                                 **string
	Stage                                     *string
	CWD                                       **string
	WatchEnabled                              *bool
	WatchCadenceMin                           *int64
	ConfluenceTestsPageID, ConfluenceTestsURL **string
	SourceKind, AccountID, SourceKey, Tags    *string
	ParentID                                  **string
	TreeKind, Folder                          *string
}

const storyColumns = `id,workspace_id,source_kind,account_id,source_key,title,url,issue_type,stage,cwd,watch_enabled,watch_cadence_min,watch_cursor,confluence_tests_page_id,confluence_tests_url,tags,parent_id,tree_kind,folder,created_by,created_at,updated_at`

type rowScanner interface{ Scan(...any) error }

func scanStory(row rowScanner, label string) (s ProductStory, err error) {
	var watch int64
	var tags *string
	var created, updated string
	err = row.Scan(&s.ID, &s.WorkspaceID, &s.SourceKind, &s.AccountID, &s.SourceKey, &s.Title, &s.URL, &s.IssueType, &s.Stage, &s.CWD, &watch, &s.WatchCadenceMin, &s.WatchCursor, &s.ConfluenceTestsPageID, &s.ConfluenceTestsURL, &tags, &s.ParentID, &s.TreeKind, &s.Folder, &s.CreatedBy, &created, &updated)
	if err != nil {
		return s, dbError(label, err)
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
	return
}
func (r *Repository) CreateStory(ctx context.Context, s NewStory) (ProductStory, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO product_stories(id,workspace_id,source_kind,account_id,source_key,title,url,issue_type,stage,cwd,watch_enabled,watch_cadence_min,watch_cursor,confluence_tests_page_id,confluence_tests_url,parent_id,tree_kind,folder,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,0,15,NULL,NULL,NULL,?,?,?,?,?,?)`, id, s.WorkspaceID, s.SourceKind, s.AccountID, s.SourceKey, s.Title, s.URL, s.IssueType, s.Stage, s.CWD, s.ParentID, s.TreeKind, s.Folder, s.CreatedBy, now, now)
		return e
	})
	if err != nil {
		return ProductStory{}, dbError("create story", err)
	}
	return r.GetStory(ctx, id)
}
func (r *Repository) storyList(ctx context.Context, label, where string, args ...any) ([]ProductStory, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT `+storyColumns+` FROM product_stories `+where, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []ProductStory{}
	for rows.Next() {
		s, e := scanStory(rows, label)
		if e != nil {
			return nil, e
		}
		out = append(out, s)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError(label, e)
	}
	return out, nil
}

// ListStories is global; WorkspaceID is provenance, not a filter.
func (r *Repository) ListStories(ctx context.Context) ([]ProductStory, error) {
	return r.storyList(ctx, "list stories", "ORDER BY created_at DESC")
}

// ListStoriesForViewer applies the workspace policy used by Product story
// detail before the library reads any story metadata.
func (r *Repository) ListStoriesForViewer(ctx context.Context, userID string) ([]ProductStory, error) {
	return r.storyList(ctx, "list visible stories", `
		WHERE workspace_id = ? OR workspace_id IN (
			SELECT workspace_id FROM workspace_members WHERE user_id = ? AND role IN (?, ?, ?)
		)
		ORDER BY created_at DESC`, workspaces.ScratchWorkspaceID, userID, auth.Viewer, auth.Editor, auth.Admin)
}

func (r *Repository) GetChildren(ctx context.Context, id string) ([]ProductStory, error) {
	return r.storyList(ctx, "get children", "WHERE parent_id=? ORDER BY created_at ASC", id)
}
func (r *Repository) ListWatching(ctx context.Context) ([]ProductStory, error) {
	return r.storyList(ctx, "list watching", "WHERE watch_enabled=1 ORDER BY created_at DESC")
}
func assign[T any](dest *T, patch *T) {
	if patch != nil {
		*dest = *patch
	}
}
func (r *Repository) UpdateStory(ctx context.Context, id string, p StoryPatch) (ProductStory, error) {
	s, e := r.GetStory(ctx, id)
	if e != nil {
		return s, e
	}
	assign(&s.Title, p.Title)
	assign(&s.URL, p.URL)
	assign(&s.IssueType, p.IssueType)
	assign(&s.Stage, p.Stage)
	assign(&s.CWD, p.CWD)
	assign(&s.WatchEnabled, p.WatchEnabled)
	assign(&s.WatchCadenceMin, p.WatchCadenceMin)
	assign(&s.ConfluenceTestsPageID, p.ConfluenceTestsPageID)
	assign(&s.ConfluenceTestsURL, p.ConfluenceTestsURL)
	assign(&s.SourceKind, p.SourceKind)
	assign(&s.AccountID, p.AccountID)
	assign(&s.SourceKey, p.SourceKey)
	assign(&s.Tags, p.Tags)
	assign(&s.ParentID, p.ParentID)
	assign(&s.TreeKind, p.TreeKind)
	assign(&s.Folder, p.Folder)
	e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `UPDATE product_stories SET title=?,url=?,issue_type=?,stage=?,cwd=?,watch_enabled=?,watch_cadence_min=?,confluence_tests_page_id=?,confluence_tests_url=?,source_kind=?,account_id=?,source_key=?,tags=?,parent_id=?,tree_kind=?,folder=?,updated_at=? WHERE id=?`, s.Title, s.URL, s.IssueType, s.Stage, s.CWD, s.WatchEnabled, s.WatchCadenceMin, s.ConfluenceTestsPageID, s.ConfluenceTestsURL, s.SourceKind, s.AccountID, s.SourceKey, s.Tags, s.ParentID, s.TreeKind, s.Folder, chronotime.Now().RFC3339(), id)
		return e
	})
	if e != nil {
		return s, dbError("update story", e)
	}
	return r.GetStory(ctx, id)
}
func (r *Repository) DeleteStory(ctx context.Context, id string) error {
	steps := [][2]string{
		{`DELETE FROM product_testcases WHERE story_id=?`, "delete story testcases"},
		{`DELETE FROM product_testcase_runs WHERE story_id=?`, "delete story testcase_runs"},
		{`DELETE FROM product_analysis_agents WHERE analysis_id IN(SELECT id FROM product_analyses WHERE story_id=?)`, "delete story analysis_agents"},
		{`DELETE FROM product_analyses WHERE story_id=?`, "delete story analyses"},
		{`DELETE FROM product_story_versions WHERE story_id=?`, "delete story versions"},
		{`DELETE FROM product_questions WHERE story_id=?`, "delete story questions"},
		{`DELETE FROM product_notes WHERE story_id=?`, "delete story notes"},
		{`DELETE FROM product_events WHERE story_id=?`, "delete story events"},
		{`DELETE FROM product_transcripts WHERE story_id=?`, "delete story transcripts"},
		{`DELETE FROM product_mockup_annotations WHERE story_id=?`, "delete story mockup annotations"},
		{`DELETE FROM product_attachments WHERE story_id=?`, "delete story attachments"},
		{`UPDATE product_stories SET parent_id=NULL WHERE parent_id=?`, "re-parent story children"},
		{`DELETE FROM product_stories WHERE id=?`, "delete story"},
	}
	label := "delete story begin"
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		for _, step := range steps {
			label = step[1]
			if _, e := tx.ExecContext(ctx, step[0], id); e != nil {
				return e
			}
		}
		label = "delete story commit"
		return nil
	})
	if e != nil {
		return dbError(label, e)
	}
	return nil
}
