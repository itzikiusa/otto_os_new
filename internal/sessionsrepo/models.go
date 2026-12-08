// Package sessionsrepo owns session persistence and recovery queries. It does
// not launch, adopt, signal, or inspect any real agent process or transcript.
package sessionsrepo

import (
	"context"
	"encoding/json"
	"sync/atomic"

	"otto/internal/sessionmodel"
)

type Session = sessionmodel.Session

type NewSession struct {
	WorkspaceID                     string
	Kind                            sessionmodel.Kind
	Provider, Title, CWD            string
	ProviderSessionID, ConnectionID *string
	CreatedBy                       string
	Meta                            json.RawMessage
}

// Validators bridge the two source cross-feature repository delegates. A
// referenced feature without its real resolver is refused, never accepted as
// a fake success. Callbacks must enforce source ownership/archive/input rules.
type Validators struct {
	ProjectContext func(context.Context, string, json.RawMessage) (*string, error)
	NetworkProfile func(context.Context, string, json.RawMessage) error
}

type Scope struct {
	WorkspaceID string
	Owner       *string
}
type ListFilter struct {
	Archived             *bool
	Kind, Status, Source *string
	Limit                *uint32
	Before               *string
	Foreground           *bool
	WithSources          []string
	IDs                  *[]string
}
type SessionRef struct{ ID, WorkspaceID string }
type SuspendedSession struct {
	ID, WorkspaceID string
	Meta            json.RawMessage
}
type DormantPass struct {
	Suspended []SuspendedSession
	Resumable []SessionRef
}
type TranscriptPathRow struct {
	ID   string
	Path *string
}
type UsageLabelRow struct {
	ID, WorkspaceID, Title, CreatedBy, Kind string
	Source                                  *string
}
type UsageAttrRow struct {
	ID, WorkspaceID, Provider, CWD string
	ProviderSessionID              *string
}

var attributionGeneration atomic.Uint64

func AttributionGeneration() uint64 { return attributionGeneration.Load() }
