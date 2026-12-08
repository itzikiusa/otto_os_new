package productrepo

import "otto/internal/chronotime"

type ProductQuestion struct {
	ID         string          `json:"id"`
	StoryID    string          `json:"story_id"`
	AnalysisID *string         `json:"analysis_id"`
	Text       string          `json:"text"`
	Rationale  string          `json:"rationale"`
	Category   string          `json:"category"`
	Status     string          `json:"status"`
	Answer     *string         `json:"answer"`
	PostedRef  *string         `json:"posted_ref"`
	CreatedBy  string          `json:"created_by"`
	CreatedAt  chronotime.Time `json:"created_at"`
	UpdatedAt  chronotime.Time `json:"updated_at"`
}
type ProductNote struct {
	ID        string          `json:"id"`
	StoryID   string          `json:"story_id"`
	Section   *string         `json:"section"`
	Body      string          `json:"body"`
	AuthorID  string          `json:"author_id"`
	CreatedAt chronotime.Time `json:"created_at"`
	UpdatedAt chronotime.Time `json:"updated_at"`
}
type ProductEvent struct {
	ID        string          `json:"id"`
	StoryID   string          `json:"story_id"`
	Section   string          `json:"section"`
	Kind      string          `json:"kind"`
	Summary   string          `json:"summary"`
	ActorID   *string         `json:"actor_id"`
	MetaJSON  *string         `json:"meta_json"`
	CreatedAt chronotime.Time `json:"created_at"`
}
type NewQuestion struct {
	StoryID    string  `json:"story_id"`
	AnalysisID *string `json:"analysis_id"`
	Text       string  `json:"text"`
	Rationale  string  `json:"rationale"`
	Category   string  `json:"category"`
	CreatedBy  string  `json:"created_by"`
}
type QuestionPatch struct {
	Text      *string  `json:"text"`
	Rationale *string  `json:"rationale"`
	Category  *string  `json:"category"`
	Status    *string  `json:"status"`
	Answer    **string `json:"answer"`
	PostedRef **string `json:"posted_ref"`
}
type NewNote struct {
	StoryID  string  `json:"story_id"`
	Section  *string `json:"section"`
	Body     string  `json:"body"`
	AuthorID string  `json:"author_id"`
}
type NewEvent struct {
	StoryID  string  `json:"story_id"`
	Section  string  `json:"section"`
	Kind     string  `json:"kind"`
	Summary  string  `json:"summary"`
	ActorID  *string `json:"actor_id"`
	MetaJSON *string `json:"meta_json"`
}
