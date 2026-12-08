package runwithotto

import (
	"encoding/json"
	"otto/internal/serdejson"
)

type LaunchRequest struct {
	SourceKind *SourceKind `json:"source_kind"`
	SourceRef  *string     `json:"source_ref"`
	URL        *string     `json:"url"`
	SeedText   *string     `json:"seed_text"`
	Mode       *Mode       `json:"mode"`
	Provider   *string     `json:"provider"`
	Model      *string     `json:"model"`
	RepoID     *string     `json:"repo_id"`
	AutoOpenPR *bool       `json:"auto_open_pr"`
	Title      *string     `json:"title"`
}
type ApproveRequest struct {
	Decision string  `json:"decision"`
	Note     *string `json:"note"`
}

func LaunchSchema() serdejson.Schema {
	fields := []serdejson.Field{}
	for _, name := range []string{"source_kind", "source_ref", "url", "seed_text", "mode", "provider", "model", "repo_id", "auto_open_pr", "title"} {
		field := serdejson.Field{Name: name, Kind: serdejson.String, Nullable: true, Default: true}
		switch name {
		case "source_kind":
			field.Kind = serdejson.Enum
			field.Variants = []string{"jira", "confluence", "github_pr", "github_issue", "channel", "product_story", "finding", "test", "scheduled_report"}
		case "mode":
			field.Kind = serdejson.Enum
			field.Variants = []string{"single_agent", "goal_loop"}
		case "auto_open_pr":
			field.Kind = serdejson.Bool
		}
		fields = append(fields, field)
	}
	return serdejson.Schema{Name: "LaunchRunReq", Fields: fields}
}
func ApproveSchema() serdejson.Schema {
	return serdejson.Schema{Name: "ApproveRunReq", Fields: []serdejson.Field{{Name: "decision", Kind: serdejson.String, Required: true}, {Name: "note", Kind: serdejson.String, Nullable: true, Default: true}}}
}
func decodeRequest(raw []byte, schema serdejson.Schema, target any) *serdejson.Error {
	fields, err := serdejson.Parse(raw, schema)
	if err != nil {
		return err
	}
	for _, field := range schema.Fields {
		raw, ok := fields[field.Name]
		if !ok || field.Kind != serdejson.Enum || string(raw) == "null" {
			continue
		}
		name, problem := serdejson.ParseEnum(raw, field.Variants)
		if problem != nil {
			return &serdejson.Error{Category: serdejson.Data, Message: problem.Error()}
		}
		fields[field.Name], _ = json.Marshal(name)
	}
	normalized, _ := json.Marshal(fields)
	if problem := json.Unmarshal(normalized, target); problem != nil {
		return &serdejson.Error{Category: serdejson.Data, Message: problem.Error()}
	}
	return nil
}
func ParseLaunchRequest(raw []byte) (LaunchRequest, *serdejson.Error) {
	var r LaunchRequest
	e := decodeRequest(raw, LaunchSchema(), &r)
	return r, e
}
func ParseApproveRequest(raw []byte) (ApproveRequest, *serdejson.Error) {
	var r ApproveRequest
	e := decodeRequest(raw, ApproveSchema(), &r)
	return r, e
}
