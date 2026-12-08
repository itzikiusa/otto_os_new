package swarm

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/textutil"
	"reflect"
)

func decodeTurn(raw []byte, schema serdejson.Schema, out any) error {
	if e := decodeRequest(raw, schema, out); e != nil {
		return e
	}
	value := reflect.ValueOf(out).Elem()
	for i := 0; i < value.NumField(); i++ {
		f := value.Field(i)
		if f.Kind() == reflect.Slice && f.IsNil() {
			f.Set(reflect.MakeSlice(f.Type(), 0, 0))
		}
	}
	return nil
}

type TurnArtifact struct {
	Type  string  `json:"type"`
	Path  *string `json:"path"`
	URL   *string `json:"url"`
	Label string  `json:"label"`
}

var TurnArtifactSchema = serdejson.Schema{Name: "TurnArtifact", Fields: []serdejson.Field{{Name: "type", Kind: serdejson.String, Nullable: false, Default: true}, {Name: "path", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "url", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "label", Kind: serdejson.String, Nullable: false, Default: true}}}

func (v *TurnArtifact) UnmarshalJSON(raw []byte) error {
	type plain TurnArtifact
	var out plain
	if e := decodeTurn(raw, TurnArtifactSchema, &out); e != nil {
		return e
	}
	*v = TurnArtifact(out)
	return nil
}

type TurnHandoff struct {
	ToRole string `json:"to_role"`
	Brief  string `json:"brief"`
}

var TurnHandoffSchema = serdejson.Schema{Name: "TurnHandoff", Fields: []serdejson.Field{{Name: "to_role", Aliases: []string{"to"}, Kind: serdejson.String, Nullable: false, Default: true}, {Name: "brief", Kind: serdejson.String, Nullable: false, Default: true}}}

func (v *TurnHandoff) UnmarshalJSON(raw []byte) error {
	type plain TurnHandoff
	var out plain
	if e := decodeTurn(raw, TurnHandoffSchema, &out); e != nil {
		return e
	}
	*v = TurnHandoff(out)
	return nil
}

type TurnReview struct {
	Of           string `json:"of"`
	ReviewerRole string `json:"reviewer_role"`
}

var TurnReviewSchema = serdejson.Schema{Name: "TurnReview", Fields: []serdejson.Field{{Name: "of", Aliases: []string{"of_artifact"}, Kind: serdejson.String, Nullable: false, Default: true}, {Name: "reviewer_role", Kind: serdejson.String, Nullable: false, Default: true}}}

func (v *TurnReview) UnmarshalJSON(raw []byte) error {
	type plain TurnReview
	var out plain
	if e := decodeTurn(raw, TurnReviewSchema, &out); e != nil {
		return e
	}
	*v = TurnReview(out)
	return nil
}

type TurnSubtask struct {
	Title           string   `json:"title"`
	Description     string   `json:"description"`
	AssigneeRole    *string  `json:"assignee_role"`
	Priority        *string  `json:"priority"`
	DependsOnTitles []string `json:"depends_on_titles"`
}

var TurnSubtaskSchema = serdejson.Schema{Name: "TurnSubtask", Fields: []serdejson.Field{{Name: "title", Kind: serdejson.String, Nullable: false, Default: true}, {Name: "description", Kind: serdejson.String, Nullable: false, Default: true}, {Name: "assignee_role", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "priority", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "depends_on_titles", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Nullable: false, Default: true}}}

func (v *TurnSubtask) UnmarshalJSON(raw []byte) error {
	type plain TurnSubtask
	var out plain
	if e := decodeTurn(raw, TurnSubtaskSchema, &out); e != nil {
		return e
	}
	*v = TurnSubtask(out)
	return nil
}

type TurnConcern struct {
	Severity string `json:"severity"`
	Text     string `json:"text"`
}

var TurnConcernSchema = serdejson.Schema{Name: "TurnConcern", Fields: []serdejson.Field{{Name: "severity", Kind: serdejson.String, Nullable: false, Default: true}, {Name: "text", Kind: serdejson.String, Nullable: false, Default: true}}}

func (v *TurnConcern) UnmarshalJSON(raw []byte) error {
	type plain TurnConcern
	var out plain
	if e := decodeTurn(raw, TurnConcernSchema, &out); e != nil {
		return e
	}
	*v = TurnConcern(out)
	return nil
}

type SwarmTurnResult struct {
	Status    string         `json:"status"`
	Summary   string         `json:"summary"`
	Artifacts []TurnArtifact `json:"artifacts"`
	Handoffs  []TurnHandoff  `json:"handoffs"`
	Reviews   []TurnReview   `json:"reviews"`
	Subtasks  []TurnSubtask  `json:"subtasks"`
	Concerns  []TurnConcern  `json:"concerns"`
}

var SwarmTurnResultSchema = serdejson.Schema{Name: "SwarmTurnResult", Fields: []serdejson.Field{{Name: "status", Kind: serdejson.String, Nullable: false, Default: true}, {Name: "summary", Kind: serdejson.String, Nullable: false, Default: true}, {Name: "artifacts", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &TurnArtifactSchema}, Nullable: false, Default: true}, {Name: "handoffs", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &TurnHandoffSchema}, Nullable: false, Default: true}, {Name: "reviews", Aliases: []string{"reviews_requested"}, Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &TurnReviewSchema}, Nullable: false, Default: true}, {Name: "subtasks", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &TurnSubtaskSchema}, Nullable: false, Default: true}, {Name: "concerns", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &TurnConcernSchema}, Nullable: false, Default: true}}}

func (v *SwarmTurnResult) UnmarshalJSON(raw []byte) error {
	type plain SwarmTurnResult
	var out plain
	if e := decodeTurn(raw, SwarmTurnResultSchema, &out); e != nil {
		return e
	}
	*v = SwarmTurnResult(out)
	return nil
}

// ParseTurnResult first captures a strict source Value whose status matches,
// then derives the DTO. A schema failure does not search later matching values.
func ParseTurnResult(text string) *SwarmTurnResult {
	var first json.RawMessage
	_, ok := textutil.ExtractJSONRawWhere(text, func(candidate string) bool {
		value, e := orderedjson.Decode([]byte(candidate))
		if e != nil {
			return false
		}
		object, ok := value.(*orderedjson.Object)
		if !ok {
			return false
		}
		status, _ := object.Get("status")
		switch status {
		case "done", "blocked", "needs_review", "in_progress":
		default:
			return false
		}
		first, e = orderedjson.Marshal(value)
		return e == nil
	})
	if !ok {
		return nil
	}
	fields, e := serdejson.ParseContent(first, SwarmTurnResultSchema)
	if e != nil {
		return nil
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return nil
	}
	var out SwarmTurnResult
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return &out
}
func TurnResultOK(text string) bool { return ParseTurnResult(text) != nil }
