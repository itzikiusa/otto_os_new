package canvas

import "otto/internal/chronotime"

const UserSnapshotEverySeconds int64 = 600
const SceneVersionsKept int64 = 30

type Scene struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	StoryID     *string         `json:"story_id"`
	Title       string          `json:"title"`
	DocJSON     string          `json:"doc_json"`
	Thumbnail   *string         `json:"thumbnail"`
	Provider    string          `json:"provider"`
	Section     *string         `json:"section"`
	SessionID   *string         `json:"session_id"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   chronotime.Time `json:"created_at"`
	UpdatedAt   chronotime.Time `json:"updated_at"`
}
type SceneSummary struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	StoryID     *string         `json:"story_id"`
	Title       string          `json:"title"`
	Thumbnail   *string         `json:"thumbnail"`
	Section     *string         `json:"section"`
	Format      *string         `json:"format"`
	CreatedAt   chronotime.Time `json:"created_at"`
	UpdatedAt   chronotime.Time `json:"updated_at"`
}
type SceneVersion struct {
	ID        string          `json:"id"`
	SceneID   string          `json:"scene_id"`
	Origin    string          `json:"origin"`
	CreatedBy *string         `json:"created_by"`
	Format    *string         `json:"format"`
	Size      int64           `json:"size"`
	CreatedAt chronotime.Time `json:"created_at"`
}
type NewScene struct {
	WorkspaceID string
	StoryID     *string
	Title       string
	DocJSON     string
	Provider    string
	Section     *string
	CreatedBy   string
}
type SceneUpdate struct {
	Title           *string
	DocJSON         *string
	Thumbnail       *string
	Provider        *string
	Section         *string
	StoryID         *string
	ExpectUpdatedAt *chronotime.Time
}
type FileStats struct{ Count, Bytes int64 }
type FileWithWorkspaces struct {
	MIME, DataURL string
	Workspaces    []string
}
