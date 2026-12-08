// Package vault owns file-backed Markdown vaults and their rebuildable indexes.
package vault

import "encoding/json"

type Heading struct {
	Level uint8  `json:"level"`
	Text  string `json:"text"`
	Line  uint32 `json:"line"`
}
type OutgoingLink struct {
	RawTarget string  `json:"raw_target"`
	DstPath   *string `json:"dst_path"`
	Kind      string  `json:"kind"`
	Anchor    *string `json:"anchor"`
	Alias     *string `json:"alias"`
}
type ParsedNote struct {
	Title          *string         `json:"title"`
	OKFType        *string         `json:"okf_type"`
	Description    *string         `json:"description"`
	Frontmatter    json.RawMessage `json:"frontmatter"`
	HasFrontmatter bool            `json:"has_frontmatter"`
	ParseError     bool            `json:"parse_error"`
	Tags           []string        `json:"tags"`
	Aliases        []string        `json:"aliases"`
	Headings       []Heading       `json:"headings"`
	Links          []OutgoingLink  `json:"links"`
	WordCount      uint64          `json:"word_count"`
}

// Source Vault DTOs: no persistence-only or synthetic wire fields.
type VaultRec struct {
	ID         int64   `json:"id"`
	WSID       string  `json:"ws_id"`
	Name       string  `json:"name"`
	RootPath   string  `json:"root_path"`
	OKF        bool    `json:"okf"`
	CreatedAt  string  `json:"created_at"`
	LastScanAt *string `json:"last_scan_at"`
	ScanState  string  `json:"scan_state"`
	Notes      int64   `json:"notes"`
	Links      int64   `json:"links"`
}

type VaultStatus struct {
	Generation      *string  `json:"generation"`
	GraphGeneration *string  `json:"graph_generation"`
	ID              int64    `json:"id"`
	ScanState       string   `json:"scan_state"`
	LastScanAt      *string  `json:"last_scan_at"`
	Notes           int64    `json:"notes"`
	Links           int64    `json:"links"`
	Unresolved      int64    `json:"unresolved"`
	Tags            int64    `json:"tags"`
	Attachments     int64    `json:"attachments"`
	TrackedRecovery []string `json:"tracked_recovery,omitempty"`
}

type DirEntry struct {
	Name     string  `json:"name"`
	Path     string  `json:"path"`
	Kind     string  `json:"kind"`
	Children int64   `json:"children"`
	Title    *string `json:"title"`
	OKFType  *string `json:"okf_type"`
	Reserved bool    `json:"reserved"`
}

type DirListing struct {
	Path    string     `json:"path"`
	Entries []DirEntry `json:"entries"`
}

type NoteMeta struct {
	Path               string             `json:"path"`
	Title              string             `json:"title"`
	OKFType            *string            `json:"okf_type"`
	Description        *string            `json:"description"`
	Frontmatter        json.RawMessage    `json:"frontmatter"`
	Tags               []string           `json:"tags"`
	Aliases            []string           `json:"aliases"`
	Headings           []Heading          `json:"headings"`
	WordCount          int64              `json:"word_count"`
	Size               int64              `json:"size"`
	Hash               string             `json:"hash"`
	Reserved           bool               `json:"reserved"`
	HasFrontmatter     bool               `json:"has_frontmatter"`
	ParseError         bool               `json:"parse_error"`
	ContentIndexStatus ContentIndexStatus `json:"content_index_status"`
}

type NoteFull struct {
	Meta     NoteMeta       `json:"meta"`
	Raw      string         `json:"raw"`
	Outgoing []OutgoingLink `json:"outgoing"`
}

type VaultTextFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Hash string `json:"hash"`
}

type WriteTextFileReq struct {
	Path    string  `json:"path"`
	Content string  `json:"content"`
	IfHash  *string `json:"if_hash"`
}

type Backlink struct {
	Path    string `json:"path"`
	Title   string `json:"title"`
	Context string `json:"context"`
	Kind    string `json:"kind"`
}

type BacklinkPage struct {
	Backlinks []Backlink `json:"backlinks"`
	Total     uint64     `json:"total"`
	Offset    uint64     `json:"offset"`
	Limit     uint64     `json:"limit"`
}

type RenameResult struct {
	From         string   `json:"from"`
	To           string   `json:"to"`
	LinksUpdated int64    `json:"links_updated"`
	LinksFailed  []string `json:"links_failed"`
}

type SearchReq struct {
	Query      string  `json:"query"`
	Tag        *string `json:"tag"`
	PathPrefix *string `json:"path_prefix"`
	OKFType    *string `json:"okf_type"`
	Limit      uint64  `json:"limit"`
}

type SearchHit struct {
	Path     string  `json:"path"`
	Title    string  `json:"title"`
	Snippet  string  `json:"snippet"`
	Score    float32 `json:"score"`
	Reserved bool    `json:"reserved"`
}

type SwitchHit struct {
	Path  string  `json:"path"`
	Title string  `json:"title"`
	Alias *string `json:"alias"`
	Score float32 `json:"score"`
}

type TagCount struct {
	Tag   string `json:"tag"`
	Count int64  `json:"count"`
}

type GraphOpts struct {
	Mode       string  `json:"mode"`
	Path       *string `json:"path"`
	Depth      uint64  `json:"depth"`
	Tags       bool    `json:"tags"`
	Orphans    *bool   `json:"orphans"`
	Reserved   bool    `json:"reserved"`
	Ghosts     bool    `json:"ghosts"`
	EdgeBudget uint64  `json:"edge_budget"`
}

type GraphPayload struct {
	Paths         []string `json:"paths"`
	Titles        []string `json:"titles"`
	Types         []uint16 `json:"types"`
	TypeLabels    []string `json:"type_labels"`
	Services      []uint16 `json:"services"`
	ServiceLabels []string `json:"service_labels"`
	TagOff        []uint32 `json:"tag_off"`
	TagIDs        []uint16 `json:"tag_ids"`
	TagLabels     []string `json:"tag_labels"`
	Flags         []uint8  `json:"flags"`
	Edges         []uint32 `json:"edges"`
	Truncated     bool     `json:"truncated"`
}

type OkfFinding struct {
	Rule    string `json:"rule"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

type OkfReport struct {
	Conformant   bool         `json:"conformant"`
	Errors       []OkfFinding `json:"errors"`
	Warnings     []OkfFinding `json:"warnings"`
	CheckedNotes int64        `json:"checked_notes"`
}

type VaultRevision struct {
	ID         string  `json:"id"`
	Path       string  `json:"path"`
	CreatedAt  string  `json:"created_at"`
	BeforeHash *string `json:"before_hash"`
	AfterHash  string  `json:"after_hash"`
	Reason     string  `json:"reason"`
	Committed  bool    `json:"committed"`
}

type VaultRevisionDetail struct {
	Revision VaultRevision `json:"-"`
	Before   *string       `json:"before"`
	After    string        `json:"after"`
}

type VaultTrashEntry struct {
	ID           string `json:"id"`
	OriginalPath string `json:"original_path"`
	StoredPath   string `json:"stored_path"`
	DeletedAt    string `json:"deleted_at"`
	Kind         string `json:"kind"`
}
