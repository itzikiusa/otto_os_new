package productrepo

import "otto/internal/chronotime"

type ProductAnalysis struct {
	ID              string           `json:"id"`
	StoryID         string           `json:"story_id"`
	SourceVersionID *string          `json:"source_version_id"`
	Status          string           `json:"status"`
	Summary         string           `json:"summary"`
	CreatedBy       string           `json:"created_by"`
	CreatedAt       chronotime.Time  `json:"created_at"`
	FinishedAt      *chronotime.Time `json:"finished_at"`
}
type ProductAnalysisAgent struct {
	ID           string           `json:"id"`
	AnalysisID   string           `json:"analysis_id"`
	Name         string           `json:"name"`
	Skill        string           `json:"skill"`
	Provider     string           `json:"provider"`
	Model        string           `json:"model"`
	Status       string           `json:"status"`
	FindingsJSON *string          `json:"findings_json"`
	Error        *string          `json:"error"`
	SessionID    *string          `json:"session_id"`
	StartedAt    *chronotime.Time `json:"started_at"`
	FinishedAt   *chronotime.Time `json:"finished_at"`
	ResumeCount  int64            `json:"resume_count"`
}
type NewAnalysis struct {
	StoryID         string  `json:"story_id"`
	SourceVersionID *string `json:"source_version_id"`
	Status          string  `json:"status"`
	CreatedBy       string  `json:"created_by"`
}
type NewAnalysisAgent struct {
	AnalysisID string  `json:"analysis_id"`
	Name       string  `json:"name"`
	Skill      string  `json:"skill"`
	Provider   string  `json:"provider"`
	Model      string  `json:"model"`
	Status     string  `json:"status"`
	SessionID  *string `json:"session_id"`
}
