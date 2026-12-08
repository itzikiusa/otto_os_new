// Package designhall implements the source Design Hall graph, independently of
// the site renderer. The initial slice is the actual read-only artifact DAO.
package designhall

import (
	"encoding/json"

	"otto/internal/chronotime"
)

// DesignArtifact mirrors otto-design/types.rs. WorkspaceID is authoritative and
// required; ProjectID is optional because an artifact may be unfiled. Joined
// fields are read projections, never a fabricated default caller workspace.
type DesignArtifact struct {
	ID                  string          `json:"id"`
	ProjectID           *string         `json:"project_id"`
	WorkspaceID         string          `json:"workspace_id"`
	Studio              string          `json:"studio"`
	Format              string          `json:"format"`
	Mime                string          `json:"mime"`
	Title               string          `json:"title"`
	Status              string          `json:"status"`
	HeadVersionID       *string         `json:"head_version_id"`
	HeadSeq             *int64          `json:"head_seq"`
	ApprovedVersionID   *string         `json:"approved_version_id"`
	Tags                []string        `json:"tags"`
	ThumbBlob           *string         `json:"thumb_blob"`
	Meta                json.RawMessage `json:"meta"`
	SourceKind          *string         `json:"source_kind"`
	SourceID            *string         `json:"source_id"`
	CreatedBy           string          `json:"created_by"`
	CreatedByKind       string          `json:"created_by_kind"`
	CreatedSessionID    *string         `json:"created_session_id"`
	CreatedAt           chronotime.Time `json:"created_at"`
	UpdatedAt           chronotime.Time `json:"updated_at"`
	CreatedByName       *string         `json:"created_by_name"`
	LastEditorID        *string         `json:"last_editor_id"`
	LastEditorKind      *string         `json:"last_editor_kind"`
	LastEditorName      *string         `json:"last_editor_name"`
	StoryIDs            []string        `json:"story_ids"`
	CreatedSessionTitle *string         `json:"created_session_title"`
}

type DesignProject struct {
	ID              string          `json:"id"`
	WorkspaceID     string          `json:"workspace_id"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	EpicStoryID     *string         `json:"epic_story_id"`
	SwarmProjectID  *string         `json:"swarm_project_id"`
	BrandKitID      *string         `json:"brand_kit_id"`
	CoverArtifactID *string         `json:"cover_artifact_id"`
	Archived        bool            `json:"archived"`
	Meta            json.RawMessage `json:"meta"`
	CreatedBy       string          `json:"created_by"`
	CreatedAt       chronotime.Time `json:"created_at"`
	UpdatedAt       chronotime.Time `json:"updated_at"`
	ArtifactCount   int64           `json:"artifact_count"`
}

type DesignVersion struct {
	ID              string          `json:"id"`
	ArtifactID      string          `json:"artifact_id"`
	Seq             int64           `json:"seq"`
	ParentVersionID *string         `json:"parent_version_id"`
	Branch          string          `json:"branch"`
	BlobSHA256      string          `json:"blob_sha256"`
	SizeBytes       int64           `json:"size_bytes"`
	Kind            string          `json:"kind"`
	AuthorKind      string          `json:"author_kind"`
	AuthorID        string          `json:"author_id"`
	SessionID       *string         `json:"session_id"`
	Message         string          `json:"message"`
	Provenance      json.RawMessage `json:"provenance"`
	CreatedAt       chronotime.Time `json:"created_at"`
	AuthorName      *string         `json:"author_name"`
}

type NewProject struct {
	WorkspaceID, Name, Description          string
	EpicStoryID, SwarmProjectID, BrandKitID *string
	Meta                                    json.RawMessage
	CreatedBy                               string
}
type NewArtifactRow struct {
	ID                                               string
	ProjectID                                        *string
	WorkspaceID, Studio, Format, Mime, Title, Status string
	Tags                                             []string
	Meta                                             json.RawMessage
	SourceKind, SourceID                             *string
	CreatedBy, CreatedByKind                         string
	CreatedSessionID                                 *string
	CreatedAt                                        *chronotime.Time
}
type NewVersion struct {
	ArtifactID, BlobSHA256             string
	SizeBytes                          int64
	Kind, Branch, AuthorKind, AuthorID string
	SessionID                          *string
	Message                            string
	Provenance                         json.RawMessage
}
type SourceKey struct{ Kind, ID string }
type Cursor struct{ Stamp, ID string }
type ArtifactFilter struct {
	Workspaces                                 *[]string
	ProjectID, Studio, Format, Status, StoryID *string
	IncludeChildren                            bool
	AuthorKind, Since, Until                   *string
	IncludeArchived                            bool
	Limit, Offset                              int64
	Cursor                                     *Cursor
}

func (f ArtifactFilter) EffectiveLimit() int64 {
	if f.Limit <= 0 {
		return 100
	}
	if f.Limit > 500 {
		return 500
	}
	return f.Limit
}

type DesignLink struct {
	ID              string          `json:"id"`
	SrcArtifactID   string          `json:"src_artifact_id"`
	SrcVersionID    *string         `json:"src_version_id"`
	SrcNode         *string         `json:"src_node"`
	DstKind         string          `json:"dst_kind"`
	DstID           string          `json:"dst_id"`
	DstNode         *string         `json:"dst_node"`
	Rel             string          `json:"rel"`
	Policy          string          `json:"policy"`
	PinnedVersionID *string         `json:"pinned_version_id"`
	Origin          string          `json:"origin"`
	Broken          bool            `json:"broken"`
	Meta            json.RawMessage `json:"meta"`
	CreatedBy       string          `json:"created_by"`
	CreatedAt       chronotime.Time `json:"created_at"`
}
type NewLink struct {
	SrcArtifactID                                 string
	SrcVersionID                                  *string
	SrcNode, DstKind, DstID, DstNode, Rel, Policy string
	PinnedVersionID                               *string
	Origin                                        string
	Broken                                        bool
	Meta                                          json.RawMessage
	CreatedBy                                     string
}
type DesignSignal struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	ArtifactID  string          `json:"artifact_id"`
	VersionID   *string         `json:"version_id"`
	Kind        string          `json:"kind"`
	ActorKind   string          `json:"actor_kind"`
	ActorID     string          `json:"actor_id"`
	SessionID   *string         `json:"session_id"`
	Payload     json.RawMessage `json:"payload"`
	CreatedAt   chronotime.Time `json:"created_at"`
}
type NewSignal struct {
	WorkspaceID, ArtifactID  string
	VersionID                *string
	Kind, ActorKind, ActorID string
	SessionID                *string
	Payload                  json.RawMessage
}
type DesignPublish struct {
	ID         string          `json:"id"`
	ArtifactID string          `json:"artifact_id"`
	VersionID  string          `json:"version_id"`
	Target     string          `json:"target"`
	URL        *string         `json:"url"`
	PinnedSet  json.RawMessage `json:"pinned_set"`
	CreatedBy  string          `json:"created_by"`
	CreatedAt  chronotime.Time `json:"created_at"`
}
type NewPublish struct {
	ArtifactID, VersionID, Target string
	URL                           *string
	PinnedSet                     json.RawMessage
	CreatedBy                     string
}
type PrunedVersions struct {
	IDs, Blobs       []string
	ReclaimableBytes int64
}
type VersionInfo struct {
	ID        string
	Seq       int64
	Kind      string
	CreatedAt chronotime.Time
}
