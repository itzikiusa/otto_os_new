package projectsrepo

import (
	"encoding/json"
	"otto/internal/serdejson"
)

var projectSchema = serdejson.Schema{Name: "Project", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true}, {Name: "workspace_id", Kind: serdejson.String, Required: true}, {Name: "swarm_id", Kind: serdejson.String, Nullable: true}, {Name: "name", Kind: serdejson.String, Required: true}, {Name: "description", Kind: serdejson.String, Required: true}, {Name: "repo_path", Kind: serdejson.String, Nullable: true}, {Name: "goal_md", Kind: serdejson.String, Required: true}, {Name: "instructions_md", Kind: serdejson.String, Required: true}, {Name: "references", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "memory_md", Kind: serdejson.String, Required: true}, {Name: "decisions_md", Kind: serdejson.String, Required: true}, {Name: "artifacts", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "status", Kind: serdejson.String, Required: true}, {Name: "context_version", Kind: serdejson.Int64, Required: true}, {Name: "created_by", Kind: serdejson.String, Required: true}, {Name: "created_at", Kind: serdejson.String, Required: true}, {Name: "updated_at", Kind: serdejson.String, Required: true},
}}

func (p *Project) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, projectSchema)
	if e != nil {
		return e
	}
	canonical, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	type value Project
	var v value
	if err = json.Unmarshal(canonical, &v); err != nil {
		return err
	}
	*p = Project(v)
	return nil
}
