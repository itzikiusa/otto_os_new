package improve

import (
	"encoding/json"
	"otto/internal/core"
	"otto/internal/serdejson"
	"strings"
)

var patchSchema = serdejson.Schema{Name: "EditPatch", Fields: []serdejson.Field{{Name: "before", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "after", Kind: serdejson.String, Required: true}}}
var editSchema = serdejson.Schema{Name: "ProposedEdit", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Default: true},
	{Name: "target_type", Kind: serdejson.Enum, Variants: []string{"skill", "memory"}, Required: true},
	{Name: "target_ref", Kind: serdejson.String, Required: true},
	{Name: "kind", Kind: serdejson.Enum, Variants: []string{"add", "modify", "remove"}, Required: true},
	{Name: "risk", Kind: serdejson.Enum, Variants: []string{"low", "structural"}, Required: true},
	{Name: "rationale", Kind: serdejson.String, Default: true},
	{Name: "evidence", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Default: true},
	{Name: "dedup_checked", Kind: serdejson.Bool, Default: true},
	{Name: "dedup_quote", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "patch", Kind: serdejson.Struct, Schema: &patchSchema, Required: true},
}}
var proposalSchema = serdejson.Schema{Name: "ImprovementProposal", Fields: []serdejson.Field{{Name: "run_summary", Kind: serdejson.String, Default: true}, {Name: "edits", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &editSchema}, Default: true}}}

func invalid(detail string) error { return core.Error{Kind: core.Invalid, Detail: detail} }
func ParseProposal(reply string) (Proposal, error) {
	stripped := strings.TrimSpace(reply)
	for strings.HasPrefix(stripped, "```json") {
		stripped = strings.TrimPrefix(stripped, "```json")
	}
	for strings.HasPrefix(stripped, "```") {
		stripped = strings.TrimPrefix(stripped, "```")
	}
	for strings.HasSuffix(stripped, "```") {
		stripped = strings.TrimSuffix(stripped, "```")
	}
	stripped = strings.TrimSpace(stripped)
	start := strings.IndexByte(stripped, '{')
	if start < 0 {
		return Proposal{}, invalid("no JSON object in proposal")
	}
	end := strings.LastIndexByte(stripped, '}') + 1
	if end == 0 {
		return Proposal{}, invalid("unterminated JSON object in proposal")
	}
	if end <= start {
		return Proposal{}, invalid("malformed JSON object in proposal")
	}
	fields, err := serdejson.Parse([]byte(stripped[start:end]), proposalSchema)
	if err != nil {
		return Proposal{}, invalid("proposal JSON: " + err.Plain())
	}
	// Serde structs also accept positional sequences. The shared parser validates
	// these shapes; project each validated nested struct before Go decoding.
	if raw, ok := fields["edits"]; ok {
		var edits []json.RawMessage
		_ = json.Unmarshal(raw, &edits)
		for i, rawEdit := range edits {
			ef, _ := serdejson.Parse(rawEdit, editSchema)
			projectUnitEnums(ef, editSchema)
			pf, _ := serdejson.Parse(ef["patch"], patchSchema)
			ef["patch"], _ = json.Marshal(pf)
			edits[i], _ = json.Marshal(ef)
		}
		fields["edits"], _ = json.Marshal(edits)
	}
	canonical, _ := json.Marshal(fields)
	proposal := Proposal{Edits: []ProposedEdit{}}
	if e := json.Unmarshal(canonical, &proposal); e != nil {
		return Proposal{}, invalid("proposal JSON: " + e.Error())
	}
	for i := range proposal.Edits {
		if proposal.Edits[i].Evidence == nil {
			proposal.Edits[i].Evidence = []string{}
		}
	}
	return proposal, nil
}

// The schema has already validated each unit enum, including its one-member
// null-map representation. Project the selected variant for Go string aliases.
func projectUnitEnums(fields map[string]json.RawMessage, schema serdejson.Schema) {
	for _, field := range schema.Fields {
		if field.Kind != serdejson.Enum {
			continue
		}
		if raw, ok := fields[field.Name]; ok {
			value, _ := serdejson.ParseEnum(raw, field.Variants)
			fields[field.Name], _ = json.Marshal(value)
		}
	}
}
