package productrepo

import "otto/internal/chronotime"

type ProductLearning struct {
	ID            string          `json:"id"`
	WorkspaceID   string          `json:"workspace_id"`
	Kind          string          `json:"kind"`
	Title         string          `json:"title"`
	Body          string          `json:"body"`
	Tags          string          `json:"tags"`
	RefsJSON      string          `json:"refs_json"`
	SourceStoryID *string         `json:"source_story_id"`
	Active        bool            `json:"active"`
	CreatedBy     string          `json:"created_by"`
	CreatedAt     chronotime.Time `json:"created_at"`
	UpdatedAt     chronotime.Time `json:"updated_at"`
}
type NewTestcase struct {
	RunID     string `json:"run_id"`
	StoryID   string `json:"story_id"`
	Title     string `json:"title"`
	Category  string `json:"category"`
	Priority  string `json:"priority"`
	StepsJSON string `json:"steps_json"`
	OrderIdx  int64  `json:"order_idx"`
}
type TestcasePatch struct {
	Title      *string  `json:"title"`
	Category   *string  `json:"category"`
	Priority   *string  `json:"priority"`
	StepsJSON  *string  `json:"steps_json"`
	Status     *string  `json:"status"`
	ReviewNote **string `json:"review_note"`
	OrderIdx   *int64   `json:"order_idx"`
}
type NewLearning struct {
	WorkspaceID   string  `json:"workspace_id"`
	Kind          string  `json:"kind"`
	Title         string  `json:"title"`
	Body          string  `json:"body"`
	Tags          string  `json:"tags"`
	RefsJSON      string  `json:"refs_json"`
	SourceStoryID *string `json:"source_story_id"`
	CreatedBy     string  `json:"created_by"`
}
type LearningPatch struct {
	Kind     *string `json:"kind"`
	Title    *string `json:"title"`
	Body     *string `json:"body"`
	Tags     *string `json:"tags"`
	RefsJSON *string `json:"refs_json"`
	Active   *bool   `json:"active"`
}
