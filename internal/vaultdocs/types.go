package vaultdocs

import (
	"encoding/json"
	"errors"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
)

type Agent struct {
	Index     uint     `json:"index"`
	Name      string   `json:"name"`
	Provider  string   `json:"provider"`
	Model     *string  `json:"model"`
	State     string   `json:"state"`
	SessionID *string  `json:"session_id"`
	Error     *string  `json:"error"`
	Drafts    []string `json:"drafts"`
}
type Summarizer struct {
	Provider  string  `json:"provider"`
	Model     *string `json:"model"`
	State     string  `json:"state"`
	SessionID *string `json:"session_id"`
	Error     *string `json:"error"`
}
type FindingEvidence struct {
	RepoPath *string `json:"repo_path"`
	Line     *uint32 `json:"line"`
	DocPath  *string `json:"doc_path"`
	Section  *string `json:"section"`
}
type Finding struct {
	Severity    string            `json:"severity"`
	Category    string            `json:"category"`
	Summary     string            `json:"summary"`
	Evidence    []FindingEvidence `json:"evidence"`
	MissedItem  string            `json:"missed_item"`
	RequiredFix string            `json:"required_fix"`
}
type Reviewer struct {
	Index     uint      `json:"index"`
	Provider  string    `json:"provider"`
	Model     *string   `json:"model"`
	Skill     string    `json:"skill"`
	Focus     *string   `json:"focus"`
	State     string    `json:"state"`
	SessionID *string   `json:"session_id"`
	Findings  []Finding `json:"findings"`
	Error     *string   `json:"error"`
}
type Revision struct {
	State        string   `json:"state"`
	SessionID    *string  `json:"session_id"`
	ChangedPaths []string `json:"changed_paths"`
	Error        *string  `json:"error"`
}
type ReviewRound struct {
	Iteration uint8      `json:"iteration"`
	State     string     `json:"state"`
	Reviewers []Reviewer `json:"reviewers"`
	Revision  Revision   `json:"revision"`
}
type Review struct {
	State            string        `json:"state"`
	MaxIterations    uint8         `json:"max_iterations"`
	CurrentIteration uint8         `json:"current_iteration"`
	Outcome          *string       `json:"outcome"`
	Reviewers        []Reviewer    `json:"reviewers"`
	Rounds           []ReviewRound `json:"rounds"`
}
type Run struct {
	ID          string     `json:"id"`
	WorkspaceID string     `json:"ws_id"`
	VaultID     int64      `json:"vault_id"`
	Kind        string     `json:"kind"`
	Prompt      string     `json:"prompt"`
	TargetDir   string     `json:"target_dir"`
	NotePath    string     `json:"note_path"`
	State       string     `json:"state"`
	Agents      []Agent    `json:"agents"`
	Summarizer  Summarizer `json:"summarizer"`
	Review      Review     `json:"review"`
	Written     []string   `json:"written"`
	Error       *string    `json:"error"`
	StartedAt   string     `json:"started_at"`
	FinishedAt  *string    `json:"finished_at"`
}

type AgentRequest struct {
	Provider string  `json:"provider"`
	Model    *string `json:"model"`
}
type SummarizerRequest struct {
	Provider *string `json:"provider"`
	Model    *string `json:"model"`
}
type ReviewerRequest struct {
	Provider string  `json:"provider"`
	Model    *string `json:"model"`
	Skill    string  `json:"skill"`
	Focus    *string `json:"focus"`
}
type ReviewRequest struct {
	Reviewers     []ReviewerRequest `json:"reviewers"`
	MaxIterations uint8             `json:"max_iterations"`
}
type RunRequest struct {
	Prompt     string             `json:"prompt"`
	TargetDir  *string            `json:"target_dir"`
	Agents     []AgentRequest     `json:"agents"`
	Summarizer *SummarizerRequest `json:"summarizer"`
	Skills     []string           `json:"skills"`
	Review     *ReviewRequest     `json:"review"`
}
type RefineRequest struct {
	Path     string  `json:"path"`
	Prompt   string  `json:"prompt"`
	Provider *string `json:"provider"`
	Model    *string `json:"model"`
}
type RefineResponse struct {
	SessionID string `json:"session_id"`
	Reply     string `json:"reply"`
}
type RefineSessionResponse struct {
	SessionID *string `json:"session_id"`
	Running   bool    `json:"running"`
}

func DefaultRevision() Revision { return Revision{State: "skipped", ChangedPaths: []string{}} }
func DefaultReview() Review {
	return Review{State: "skipped", MaxIterations: 3, Reviewers: []Reviewer{}, Rounds: []ReviewRound{}}
}
func IsTerminal(state string) bool {
	switch state {
	case "done", "done_with_findings", "error", "cancelled", "interrupted":
		return true
	}
	return false
}
func DecodeFindings(raw []byte) ([]Finding, error) {
	if _, e := serdejson.ParseField(raw, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &findingSchema}}); e != nil {
		return nil, errors.New(e.Plain())
	}
	canonical, e := sourceFieldJSON(raw, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &findingSchema}})
	if e != nil {
		return nil, e
	}
	var result []Finding
	e = json.Unmarshal(canonical, &result)
	return result, e
}

var agentSchema = serdejson.Schema{Name: "VaultDocsAgent", DenyUnknown: false, Fields: []serdejson.Field{
	{Name: "index", Kind: serdejson.Usize, Required: true, Nullable: false, Default: false},
	{Name: "name", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "provider", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "model", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
	{Name: "state", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "session_id", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
	{Name: "error", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
	{Name: "drafts", Kind: serdejson.Array, Required: true, Nullable: false, Default: false, Element: &serdejson.Field{Kind: serdejson.String}},
}}

func (p *Agent) UnmarshalJSON(raw []byte) error {
	type alias Agent
	var v alias
	if e := sourceDecode(raw, agentSchema, &v); e != nil {
		return e
	}
	*p = Agent(v)
	return nil
}

var summarizerSchema = serdejson.Schema{Name: "VaultDocsSummarizer", DenyUnknown: false, Fields: []serdejson.Field{
	{Name: "provider", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "model", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
	{Name: "state", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "session_id", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
	{Name: "error", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
}}

func (p *Summarizer) UnmarshalJSON(raw []byte) error {
	type alias Summarizer
	var v alias
	if e := sourceDecode(raw, summarizerSchema, &v); e != nil {
		return e
	}
	*p = Summarizer(v)
	return nil
}

var evidenceSchema = serdejson.Schema{Name: "VaultDocsFindingEvidence", DenyUnknown: true, Fields: []serdejson.Field{
	{Name: "repo_path", Kind: serdejson.String, Required: false, Nullable: true, Default: true},
	{Name: "line", Kind: serdejson.Uint32, Required: false, Nullable: true, Default: true},
	{Name: "doc_path", Kind: serdejson.String, Required: false, Nullable: true, Default: true},
	{Name: "section", Kind: serdejson.String, Required: false, Nullable: true, Default: true},
}}

func (p *FindingEvidence) UnmarshalJSON(raw []byte) error {
	type alias FindingEvidence
	var v alias
	if e := sourceDecode(raw, evidenceSchema, &v); e != nil {
		return e
	}
	*p = FindingEvidence(v)
	return nil
}

var findingSchema = serdejson.Schema{Name: "VaultDocsFinding", DenyUnknown: true, Fields: []serdejson.Field{
	{Name: "severity", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "category", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "summary", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "evidence", Kind: serdejson.Array, Required: true, Nullable: false, Default: false, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &evidenceSchema}},
	{Name: "missed_item", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "required_fix", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
}}

func (p *Finding) UnmarshalJSON(raw []byte) error {
	type alias Finding
	var v alias
	if e := sourceDecode(raw, findingSchema, &v); e != nil {
		return e
	}
	*p = Finding(v)
	return nil
}

var reviewerSchema = serdejson.Schema{Name: "VaultDocsReviewer", DenyUnknown: false, Fields: []serdejson.Field{
	{Name: "index", Kind: serdejson.Usize, Required: true, Nullable: false, Default: false},
	{Name: "provider", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "model", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
	{Name: "skill", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "focus", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
	{Name: "state", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "session_id", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
	{Name: "findings", Kind: serdejson.Array, Required: false, Nullable: false, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &findingSchema}},
	{Name: "error", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
}}

func (p *Reviewer) UnmarshalJSON(raw []byte) error {
	type alias Reviewer
	v := alias{Findings: []Finding{}}
	if e := sourceDecode(raw, reviewerSchema, &v); e != nil {
		return e
	}
	*p = Reviewer(v)
	return nil
}

var revisionSchema = serdejson.Schema{Name: "VaultDocsRevision", DenyUnknown: false, Fields: []serdejson.Field{
	{Name: "state", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "session_id", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
	{Name: "changed_paths", Kind: serdejson.Array, Required: false, Nullable: false, Default: true, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "error", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
}}

func (p *Revision) UnmarshalJSON(raw []byte) error {
	type alias Revision
	v := alias{ChangedPaths: []string{}}
	if e := sourceDecode(raw, revisionSchema, &v); e != nil {
		return e
	}
	*p = Revision(v)
	return nil
}

var roundSchema = serdejson.Schema{Name: "VaultDocsReviewRound", DenyUnknown: false, Fields: []serdejson.Field{
	{Name: "iteration", Kind: serdejson.Uint8, Required: true, Nullable: false, Default: false},
	{Name: "state", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "reviewers", Kind: serdejson.Array, Required: true, Nullable: false, Default: false, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &reviewerSchema}},
	{Name: "revision", Kind: serdejson.Struct, Required: false, Nullable: false, Default: true, Schema: &revisionSchema},
}}

func (p *ReviewRound) UnmarshalJSON(raw []byte) error {
	type alias ReviewRound
	v := alias{Revision: DefaultRevision()}
	if e := sourceDecode(raw, roundSchema, &v); e != nil {
		return e
	}
	*p = ReviewRound(v)
	return nil
}

var reviewSchema = serdejson.Schema{Name: "VaultDocsReview", DenyUnknown: false, Fields: []serdejson.Field{
	{Name: "state", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "max_iterations", Kind: serdejson.Uint8, Required: true, Nullable: false, Default: false},
	{Name: "current_iteration", Kind: serdejson.Uint8, Required: true, Nullable: false, Default: false},
	{Name: "outcome", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
	{Name: "reviewers", Kind: serdejson.Array, Required: false, Nullable: false, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &reviewerSchema}},
	{Name: "rounds", Kind: serdejson.Array, Required: false, Nullable: false, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &roundSchema}},
}}

func (p *Review) UnmarshalJSON(raw []byte) error {
	type alias Review
	v := alias{Reviewers: []Reviewer{}, Rounds: []ReviewRound{}}
	if e := sourceDecode(raw, reviewSchema, &v); e != nil {
		return e
	}
	*p = Review(v)
	return nil
}

var runSchema = serdejson.Schema{Name: "VaultDocsRun", DenyUnknown: false, Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "ws_id", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "vault_id", Kind: serdejson.Int64, Required: true, Nullable: false, Default: false},
	{Name: "kind", Kind: serdejson.String, Required: false, Nullable: false, Default: true},
	{Name: "prompt", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "target_dir", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "note_path", Kind: serdejson.String, Required: false, Nullable: false, Default: true},
	{Name: "state", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "agents", Kind: serdejson.Array, Required: true, Nullable: false, Default: false, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &agentSchema}},
	{Name: "summarizer", Kind: serdejson.Struct, Required: true, Nullable: false, Default: false, Schema: &summarizerSchema},
	{Name: "review", Kind: serdejson.Struct, Required: false, Nullable: false, Default: true, Schema: &reviewSchema},
	{Name: "written", Kind: serdejson.Array, Required: true, Nullable: false, Default: false, Element: &serdejson.Field{Kind: serdejson.String}},
	{Name: "error", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
	{Name: "started_at", Kind: serdejson.String, Required: true, Nullable: false, Default: false},
	{Name: "finished_at", Kind: serdejson.String, Required: false, Nullable: true, Default: false},
}}

func (p *Run) UnmarshalJSON(raw []byte) error {
	type alias Run
	v := alias{Kind: "docs", Review: DefaultReview()}
	if e := sourceDecode(raw, runSchema, &v); e != nil {
		return e
	}
	*p = Run(v)
	return nil
}
func (p Run) MarshalJSON() ([]byte, error) {
	type alias Run
	if p.Agents == nil {
		p.Agents = []Agent{}
	}
	if p.Written == nil {
		p.Written = []string{}
	}
	return orderedjson.Marshal(alias(p))
}
func (p Agent) MarshalJSON() ([]byte, error) {
	type alias Agent
	if p.Drafts == nil {
		p.Drafts = []string{}
	}
	return orderedjson.Marshal(alias(p))
}
func (p Finding) MarshalJSON() ([]byte, error) {
	type alias Finding
	if p.Evidence == nil {
		p.Evidence = []FindingEvidence{}
	}
	return orderedjson.Marshal(alias(p))
}
func (p Reviewer) MarshalJSON() ([]byte, error) {
	type alias Reviewer
	if p.Findings == nil {
		p.Findings = []Finding{}
	}
	return orderedjson.Marshal(alias(p))
}
func (p Revision) MarshalJSON() ([]byte, error) {
	type alias Revision
	if p.ChangedPaths == nil {
		p.ChangedPaths = []string{}
	}
	return orderedjson.Marshal(alias(p))
}
func (p ReviewRound) MarshalJSON() ([]byte, error) {
	type alias ReviewRound
	if p.Reviewers == nil {
		p.Reviewers = []Reviewer{}
	}
	return orderedjson.Marshal(alias(p))
}
func (p Review) MarshalJSON() ([]byte, error) {
	type alias Review
	if p.Reviewers == nil {
		p.Reviewers = []Reviewer{}
	}
	if p.Rounds == nil {
		p.Rounds = []ReviewRound{}
	}
	return orderedjson.Marshal(alias(p))
}
