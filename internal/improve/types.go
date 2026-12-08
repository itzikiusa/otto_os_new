// Package improve owns source review-feedback learning and its narrative-run
// primitives. Scheduled/evolve/HTTP entry points are separate migration scopes.
package improve

import "otto/internal/chronotime"

type Autonomy string

const (
	Tiered  Autonomy = "tiered"
	Propose Autonomy = "propose"
	Auto    Autonomy = "auto"
)

type Target string

const (
	Skill  Target = "skill"
	Memory Target = "memory"
)

type EditKind string

const (
	Add    EditKind = "add"
	Modify EditKind = "modify"
	Remove EditKind = "remove"
)

type Risk string

const (
	Low        Risk = "low"
	Structural Risk = "structural"
)

type Disposition string

const (
	Apply Disposition = "apply"
	Queue Disposition = "queue"
)

type Config struct {
	Enabled        bool             `json:"enabled"`
	CadenceMinutes uint32           `json:"cadence_minutes"`
	LookbackHours  uint32           `json:"lookback_hours"`
	SkillAllowlist []string         `json:"skill_allowlist"`
	Autonomy       Autonomy         `json:"autonomy"`
	Providers      []string         `json:"providers"`
	LiveEvolve     bool             `json:"live_evolve"`
	LastRunAt      *chronotime.Time `json:"last_run_at"`
	NextRunAt      *chronotime.Time `json:"next_run_at"`
}
type Proposal struct {
	RunSummary string         `json:"run_summary"`
	Edits      []ProposedEdit `json:"edits"`
}
type ProposedEdit struct {
	ID           string    `json:"id"`
	TargetType   Target    `json:"target_type"`
	TargetRef    string    `json:"target_ref"`
	Kind         EditKind  `json:"kind"`
	Risk         Risk      `json:"risk"`
	Rationale    string    `json:"rationale"`
	Evidence     []string  `json:"evidence"`
	DedupChecked bool      `json:"dedup_checked"`
	DedupQuote   *string   `json:"dedup_quote"`
	Patch        EditPatch `json:"patch"`
}
type EditPatch struct {
	Before *string `json:"before"`
	After  string  `json:"after"`
}
