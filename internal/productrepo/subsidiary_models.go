package productrepo

import "otto/internal/chronotime"

type ProductAttachment struct {
	ID          string          `json:"id"`
	StoryID     string          `json:"story_id"`
	WorkspaceID string          `json:"workspace_id"`
	Filename    string          `json:"filename"`
	Mime        string          `json:"mime"`
	SizeBytes   int64           `json:"size_bytes"`
	SHA256      *string         `json:"sha256"`
	StoragePath string          `json:"storage_path"`
	Kind        string          `json:"kind"`
	Source      string          `json:"source"`
	MetaJSON    *string         `json:"meta_json"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   chronotime.Time `json:"created_at"`
	UpdatedAt   chronotime.Time `json:"updated_at"`
}
type NewAttachment struct {
	StoryID     string  `json:"story_id"`
	WorkspaceID string  `json:"workspace_id"`
	Filename    string  `json:"filename"`
	Mime        string  `json:"mime"`
	SizeBytes   int64   `json:"size_bytes"`
	SHA256      *string `json:"sha256"`
	StoragePath string  `json:"storage_path"`
	Kind        string  `json:"kind"`
	Source      string  `json:"source"`
	MetaJSON    *string `json:"meta_json"`
	CreatedBy   string  `json:"created_by"`
}
type AttachmentPatch struct {
	Kind     *string `json:"kind"`
	Filename *string `json:"filename"`
}
type MockupAnnotation struct {
	ID           string          `json:"id"`
	AttachmentID string          `json:"attachment_id"`
	StoryID      string          `json:"story_id"`
	WorkspaceID  string          `json:"workspace_id"`
	XPct         float64         `json:"x_pct"`
	YPct         float64         `json:"y_pct"`
	Body         string          `json:"body"`
	Resolved     bool            `json:"resolved"`
	AuthorID     string          `json:"author_id"`
	CreatedAt    chronotime.Time `json:"created_at"`
	UpdatedAt    chronotime.Time `json:"updated_at"`
}
type NewAnnotation struct {
	AttachmentID string  `json:"attachment_id"`
	StoryID      string  `json:"story_id"`
	WorkspaceID  string  `json:"workspace_id"`
	XPct         float64 `json:"x_pct"`
	YPct         float64 `json:"y_pct"`
	Body         string  `json:"body"`
	AuthorID     string  `json:"author_id"`
}
type AnnotationPatch struct {
	Body     *string `json:"body"`
	Resolved *bool   `json:"resolved"`
}
type DiscoveryRun struct {
	ID          string          `json:"id"`
	StoryID     string          `json:"story_id"`
	WorkspaceID string          `json:"workspace_id"`
	SwarmID     string          `json:"swarm_id"`
	ProjectID   string          `json:"project_id"`
	Status      string          `json:"status"`
	BriefMD     string          `json:"brief_md"`
	ReportMD    *string         `json:"report_md"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   chronotime.Time `json:"created_at"`
	UpdatedAt   chronotime.Time `json:"updated_at"`
}
type NewDiscoveryRun struct {
	StoryID     string `json:"story_id"`
	WorkspaceID string `json:"workspace_id"`
	SwarmID     string `json:"swarm_id"`
	ProjectID   string `json:"project_id"`
	BriefMD     string `json:"brief_md"`
	CreatedBy   string `json:"created_by"`
}
type RefinementThread struct {
	ID             string          `json:"id"`
	StoryID        string          `json:"story_id"`
	WorkspaceID    string          `json:"workspace_id"`
	DiscoveryRunID *string         `json:"discovery_run_id"`
	CWD            string          `json:"cwd"`
	Title          string          `json:"title"`
	Status         string          `json:"status"`
	Model          *string         `json:"model"`
	CreatedBy      string          `json:"created_by"`
	CreatedAt      chronotime.Time `json:"created_at"`
	UpdatedAt      chronotime.Time `json:"updated_at"`
}
type RefinementMessage struct {
	ID        string          `json:"id"`
	ThreadID  string          `json:"thread_id"`
	Role      string          `json:"role"`
	Body      string          `json:"body"`
	MetaJSON  *string         `json:"meta_json"`
	CreatedAt chronotime.Time `json:"created_at"`
}
type NewRefinementThread struct {
	StoryID        string  `json:"story_id"`
	WorkspaceID    string  `json:"workspace_id"`
	DiscoveryRunID *string `json:"discovery_run_id"`
	CWD            string  `json:"cwd"`
	Title          string  `json:"title"`
	Model          *string `json:"model"`
	CreatedBy      string  `json:"created_by"`
}
type NewRefinementMessage struct {
	ThreadID string  `json:"thread_id"`
	Role     string  `json:"role"`
	Body     string  `json:"body"`
	MetaJSON *string `json:"meta_json"`
}
type DiscoveryChat struct {
	ID          string          `json:"id"`
	StoryID     string          `json:"story_id"`
	WorkspaceID string          `json:"workspace_id"`
	CWD         string          `json:"cwd"`
	Title       string          `json:"title"`
	Status      string          `json:"status"`
	Model       *string         `json:"model"`
	SessionID   *string         `json:"session_id"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   chronotime.Time `json:"created_at"`
	UpdatedAt   chronotime.Time `json:"updated_at"`
}
type DiscoveryChatMessage struct {
	ID          string          `json:"id"`
	ChatID      string          `json:"chat_id"`
	Role        string          `json:"role"`
	Body        string          `json:"body"`
	ActionsJSON *string         `json:"actions_json"`
	MetaJSON    *string         `json:"meta_json"`
	CreatedAt   chronotime.Time `json:"created_at"`
}
type NewDiscoveryChat struct {
	StoryID     string  `json:"story_id"`
	WorkspaceID string  `json:"workspace_id"`
	CWD         string  `json:"cwd"`
	Title       string  `json:"title"`
	Model       *string `json:"model"`
	CreatedBy   string  `json:"created_by"`
}
type NewDiscoveryChatMessage struct {
	ChatID      string  `json:"chat_id"`
	Role        string  `json:"role"`
	Body        string  `json:"body"`
	ActionsJSON *string `json:"actions_json"`
	MetaJSON    *string `json:"meta_json"`
}
