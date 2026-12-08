// Package workbench owns source-compatible per-user scratch documents and their
// complete content-addressed history. It borrows the application's Store.
package workbench

import "otto/internal/chronotime"

const CoalesceSeconds int64 = 60
const MaxContentBytes = 5 * 1024 * 1024
const MaxAssetBytes = 20 * 1024 * 1024
const ScopeWorkspace = "workspace"
const ScopeGlobal = "global"

type Doc struct {
	ID          string           `json:"id"`
	WorkspaceID string           `json:"workspace_id"`
	OwnerID     string           `json:"owner_id"`
	Scope       string           `json:"scope"`
	Name        string           `json:"name"`
	Language    string           `json:"language"`
	Pinned      bool             `json:"pinned"`
	Folder      string           `json:"folder"`
	Tags        []string         `json:"tags"`
	Size        int64            `json:"size"`
	Rev         int64            `json:"rev"`
	ContentHash string           `json:"content_hash"`
	CreatedAt   chronotime.Time  `json:"created_at"`
	UpdatedAt   chronotime.Time  `json:"updated_at"`
	DeletedAt   *chronotime.Time `json:"deleted_at"`
}
type DocFull struct {
	Doc
	Content string `json:"content"`
}
type NewDoc struct {
	Name     string    `json:"name"`
	Language *string   `json:"language"`
	Content  *string   `json:"content"`
	Folder   *string   `json:"folder"`
	Tags     *[]string `json:"tags"`
	Pinned   *bool     `json:"pinned"`
	Scope    *string   `json:"scope"`
}
type Patch struct {
	Content    *string   `json:"content"`
	Name       *string   `json:"name"`
	Language   *string   `json:"language"`
	Pinned     *bool     `json:"pinned"`
	Folder     *string   `json:"folder"`
	Tags       *[]string `json:"tags"`
	Scope      *string   `json:"scope"`
	Checkpoint bool      `json:"checkpoint"`
	ClientID   *string   `json:"client_id"`
	IfHash     *string   `json:"if_hash"`
}
type Revision struct {
	Seq          int64           `json:"seq"`
	Kind         string          `json:"kind"`
	ContentHash  string          `json:"content_hash"`
	Size         int64           `json:"size"`
	CreatedAt    chronotime.Time `json:"created_at"`
	UpdatedAt    chronotime.Time `json:"updated_at"`
	Saves        int64           `json:"saves"`
	RestoredFrom *int64          `json:"restored_from"`
}
type RevisionDetail struct {
	DocID string `json:"doc_id"`
	Revision
	Content string `json:"content"`
}
type DiffLine struct {
	Op      string `json:"op"`
	Text    string `json:"text"`
	OldLine *int   `json:"old_line"`
	NewLine *int   `json:"new_line"`
}
type Diff struct {
	DocID   string     `json:"doc_id"`
	From    int64      `json:"from"`
	To      *int64     `json:"to"`
	Added   int        `json:"added"`
	Removed int        `json:"removed"`
	Lines   []DiffLine `json:"lines"`
}
type Asset struct {
	ID        string          `json:"id"`
	Mime      string          `json:"mime"`
	Size      int64           `json:"size"`
	SHA256    string          `json:"sha256"`
	CreatedAt chronotime.Time `json:"created_at"`
}
