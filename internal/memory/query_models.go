package memory

type SearchMode string

const (
	Hybrid   SearchMode = "hybrid"
	Semantic SearchMode = "semantic"
	Keyword  SearchMode = "keyword"
)

type MemoryQuery struct {
	Text                *string    `json:"text"`
	Collection          *string    `json:"collection"`
	Scope               *Scope     `json:"scope"`
	StoryID             *string    `json:"story_id"`
	Kinds               []string   `json:"kinds"`
	Tags                []string   `json:"tags"`
	Entities            []string   `json:"entities"`
	K                   uint64     `json:"k"`
	Mode                SearchMode `json:"mode"`
	IncludeInactive     bool       `json:"include_inactive"`
	RecencyHalfLifeDays *float32   `json:"recency_half_life_days"`
	Viewer              *string    `json:"-"`
}
type ContextReason struct {
	Kind   string  `json:"kind"`
	Detail string  `json:"detail"`
	Score  float32 `json:"score"`
}
type MemoryHit struct {
	Memory  Memory          `json:"memory"`
	Score   float32         `json:"score"`
	Why     []string        `json:"why"`
	Reasons []ContextReason `json:"reasons"`
}
type RecallOpts struct {
	Focus       *string  `json:"focus"`
	TokenBudget uint64   `json:"token_budget"`
	Kinds       []string `json:"kinds"`
	Viewer      *string  `json:"-"`
}
type BriefSection struct {
	Heading string      `json:"heading"`
	BodyMD  string      `json:"body_md"`
	Refs    []MemoryRef `json:"refs"`
}
type RecallBrief struct {
	StoryID       string         `json:"story_id"`
	Sections      []BriefSection `json:"sections"`
	TokenEstimate uint64         `json:"token_estimate"`
	Used          []string       `json:"used"`
}
