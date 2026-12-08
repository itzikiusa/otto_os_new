// Package review ports the source review domain, repositories, owned session
// runtime and explicit HTTP handlers. Hosts supply actual dependencies and mount
// routes; importing this package never starts work or discovers user profiles.
package review

import "otto/internal/chronotime"

type Mode string

const (
	FanOut       Mode = "fan_out"
	Orchestrator Mode = "orchestrator"
)

func ParseMode(s string) *Mode {
	s = trim(s)
	if s == string(FanOut) || s == string(Orchestrator) {
		m := Mode(s)
		return &m
	}
	return nil
}

type AgentConfig struct {
	Name      string   `json:"name"`
	Provider  string   `json:"provider"`
	Providers []string `json:"providers"`
	Model     string   `json:"model"`
	Prompt    string   `json:"prompt"`
	Skill     string   `json:"skill"`
}
type Config struct {
	Agents         []AgentConfig `json:"agents"`
	Summarizer     AgentConfig   `json:"summarizer"`
	CustomPresets  []AgentConfig `json:"custom_presets"`
	MaxAttempts    *uint32       `json:"max_attempts"`
	TimeoutSeconds *uint64       `json:"timeout_secs"`
	Mode           *Mode         `json:"mode,omitempty"`
}
type ConfigPreset struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Config Config `json:"config"`
}
type RepoBinding struct {
	PresetID *string `json:"preset_id"`
	Config   *Config `json:"config"`
}
type Branches struct {
	Source, Dest string
	CheckedOut   bool
}
type Finding struct {
	Path     *string `json:"path"`
	Line     *uint32 `json:"line"`
	LineEnd  *uint32 `json:"line_end,omitempty"`
	Severity string  `json:"severity"`
	Body     string  `json:"body"`
	Lens     *string `json:"lens,omitempty"`
}
type Comment struct {
	ID        string          `json:"id"`
	ReviewID  string          `json:"review_id"`
	Path      *string         `json:"path"`
	Line      *uint32         `json:"line"`
	Severity  CommentSeverity `json:"severity"`
	Body      string          `json:"body"`
	State     CommentState    `json:"state"`
	Posted    bool            `json:"posted"`
	CreatedAt chronotime.Time `json:"created_at"`
}
type AgentState struct {
	Name         string    `json:"name"`
	Provider     string    `json:"provider"`
	Model        string    `json:"model"`
	Status       string    `json:"status"`
	Note         string    `json:"note"`
	CommentCount uint32    `json:"comment_count"`
	SessionID    *string   `json:"session_id"`
	Findings     []Finding `json:"findings"`
	Fallback     bool      `json:"fallback,omitempty"`
	Lens         string    `json:"lens,omitempty"`
	LensSlugs    []string  `json:"lens_slugs,omitempty"`
}
type DraftComment struct {
	Path         *string `json:"path"`
	Line         *uint32 `json:"line"`
	LineEnd      *uint32 `json:"line_end"`
	Severity     string  `json:"severity"`
	Body         string  `json:"body"`
	Category     *string `json:"category"`
	Title        *string `json:"title"`
	Evidence     *string `json:"evidence"`
	Reasoning    *string `json:"reasoning"`
	SuggestedFix *string `json:"suggested_fix"`
}
type OrchestratorLens struct {
	Name, Slug, SkillText, Instructions string
	ReadOnly                            bool
}
type AgentRun struct {
	DisplayName, Lens, Provider, Model, PromptLens string
	Lenses                                         []OrchestratorLens
}

func (r AgentRun) LensSlugs() []string {
	out := []string{}
	for _, l := range r.Lenses {
		out = append(out, l.Slug)
	}
	return out
}

type ReviewStatus string

const (
	ReviewRunning   ReviewStatus = "running"
	ReviewDone      ReviewStatus = "done"
	ReviewError     ReviewStatus = "error"
	ReviewCancelled ReviewStatus = "cancelled"
)

type CommentSeverity string

const (
	CommentInfo CommentSeverity = "info"
	CommentWarn CommentSeverity = "warn"
	CommentBug  CommentSeverity = "bug"
)

type CommentState string

const (
	CommentDraft    CommentState = "draft"
	CommentApproved CommentState = "approved"
	CommentDeclined CommentState = "declined"
)

type Review struct {
	ID              string          `json:"id"`
	RepoID          string          `json:"repo_id"`
	PRNumber        uint64          `json:"pr_number"`
	Status          ReviewStatus    `json:"status"`
	Error           *string         `json:"error"`
	Comments        []Comment       `json:"comments"`
	Agents          []AgentState    `json:"agents"`
	CreatedAt       chronotime.Time `json:"created_at"`
	Verdict         *string         `json:"verdict"`
	BlockerCount    *uint32         `json:"blocker_count"`
	SummaryMD       *string         `json:"summary_md"`
	SummaryFallback *bool           `json:"summary_fallback,omitempty"`
}
type RunContext struct {
	SourceBranch *string
	Cwd          *string
	HeadSHA      *string
}
