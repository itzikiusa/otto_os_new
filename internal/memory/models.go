// Package memory ports the source workspace keyword-memory service.
package memory

import (
	"encoding/json"
	"fmt"
)

type Scope string

const (
	Workspace Scope = "workspace"
	Story     Scope = "story"
	Entity    Scope = "entity"
)

func (s *Scope) UnmarshalJSON(raw []byte) error {
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	switch Scope(v) {
	case Workspace, Story, Entity:
		*s = Scope(v)
		return nil
	}
	return fmt.Errorf("unknown Scope %q", v)
}

type MemoryRef struct {
	Kind  string  `json:"kind"`
	Ref   string  `json:"ref"`
	URL   *string `json:"url"`
	Label *string `json:"label"`
}
type NewMemory struct {
	Collection string      `json:"collection"`
	RecordType string      `json:"record_type"`
	Scope      Scope       `json:"scope"`
	StoryID    *string     `json:"story_id"`
	Kind       string      `json:"kind"`
	Title      string      `json:"title"`
	Body       string      `json:"body"`
	Entities   []string    `json:"entities"`
	Tags       []string    `json:"tags"`
	SourceKind string      `json:"source_kind"`
	SourceRef  *string     `json:"source_ref"`
	Refs       []MemoryRef `json:"refs"`
	Confidence *float32    `json:"confidence"`
	Salience   *float32    `json:"salience"`
	Visibility string      `json:"visibility"`
}

func DefaultNewMemory() NewMemory {
	return NewMemory{Collection: "product", RecordType: "item", Visibility: "shared", Entities: []string{}, Tags: []string{}, Refs: []MemoryRef{}}
}

type Memory struct {
	ID             string      `json:"id"`
	WorkspaceID    string      `json:"workspace_id"`
	Collection     string      `json:"collection"`
	RecordType     string      `json:"record_type"`
	Scope          Scope       `json:"scope"`
	StoryID        *string     `json:"story_id"`
	Kind           string      `json:"kind"`
	Title          string      `json:"title"`
	Body           string      `json:"body"`
	Entities       []string    `json:"entities"`
	Tags           []string    `json:"tags"`
	SourceKind     string      `json:"source_kind"`
	SourceRef      *string     `json:"source_ref"`
	Refs           []MemoryRef `json:"refs"`
	Confidence     float32     `json:"confidence"`
	Salience       float32     `json:"salience"`
	ContentHash    string      `json:"content_hash"`
	Active         bool        `json:"active"`
	SupersededBy   *string     `json:"superseded_by"`
	Version        int64       `json:"version"`
	CreatedBy      string      `json:"created_by"`
	CreatedAt      string      `json:"created_at"`
	UpdatedAt      string      `json:"updated_at"`
	LastAccessedAt *string     `json:"last_accessed_at"`
	AccessCount    int64       `json:"access_count"`
	ExpiresAt      *string     `json:"expires_at"`
	Visibility     string      `json:"visibility"`
	State          string      `json:"state"`
	ProvenanceJSON *string     `json:"provenance_json"`
	ForgottenAt    *int64      `json:"forgotten_at"`
	UndoToken      *string     `json:"-"`
}
type SaveOutcome string

const (
	Created     SaveOutcome = "created"
	Reactivated SaveOutcome = "reactivated"
	Existing    SaveOutcome = "existing"
)

func (o SaveOutcome) IsNew() bool { return o != Existing }

type Saved struct {
	Memory  Memory
	Outcome SaveOutcome
}
