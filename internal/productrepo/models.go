package productrepo

import "otto/internal/chronotime"

type ProductStory struct {
	ID                    string          `json:"id"`
	WorkspaceID           string          `json:"workspace_id"`
	SourceKind            string          `json:"source_kind"`
	AccountID             string          `json:"account_id"`
	SourceKey             string          `json:"source_key"`
	Title                 string          `json:"title"`
	URL                   string          `json:"url"`
	IssueType             *string         `json:"issue_type"`
	Stage                 string          `json:"stage"`
	CWD                   *string         `json:"cwd"`
	WatchEnabled          bool            `json:"watch_enabled"`
	WatchCadenceMin       int64           `json:"watch_cadence_min"`
	WatchCursor           *string         `json:"watch_cursor"`
	ConfluenceTestsPageID *string         `json:"confluence_tests_page_id"`
	ConfluenceTestsURL    *string         `json:"confluence_tests_url"`
	Tags                  string          `json:"tags"`
	ParentID              *string         `json:"parent_id"`
	TreeKind              string          `json:"tree_kind"`
	Folder                string          `json:"folder"`
	CreatedBy             string          `json:"created_by"`
	CreatedAt             chronotime.Time `json:"created_at"`
	UpdatedAt             chronotime.Time `json:"updated_at"`
}

type ProductTestcaseRun struct {
	ID               string          `json:"id"`
	StoryID          string          `json:"story_id"`
	Status           string          `json:"status"`
	ConfluencePageID *string         `json:"confluence_page_id"`
	ConfluenceURL    *string         `json:"confluence_url"`
	CreatedBy        string          `json:"created_by"`
	CreatedAt        chronotime.Time `json:"created_at"`
}

type ProductTestcase struct {
	ID         string          `json:"id"`
	RunID      string          `json:"run_id"`
	StoryID    string          `json:"story_id"`
	Title      string          `json:"title"`
	Category   string          `json:"category"`
	Priority   string          `json:"priority"`
	StepsJSON  string          `json:"steps_json"`
	Status     string          `json:"status"`
	ReviewNote *string         `json:"review_note"`
	OrderIdx   int64           `json:"order_idx"`
	CreatedAt  chronotime.Time `json:"created_at"`
	UpdatedAt  chronotime.Time `json:"updated_at"`
}
