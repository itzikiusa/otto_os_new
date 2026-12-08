package projectsrepo

import (
	"encoding/json"
	"otto/internal/core"
	"otto/internal/serdejson"
	"strings"
)

// ProjectInput is the complete editable common surface. Execution fields owned
// by Swarm are intentionally absent and never overwritten by a common update.
type ProjectInput struct {
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	RepoPath       *string  `json:"repo_path"`
	GoalMD         string   `json:"goal_md"`
	InstructionsMD string   `json:"instructions_md"`
	References     []string `json:"references"`
	MemoryMD       string   `json:"memory_md"`
	DecisionsMD    string   `json:"decisions_md"`
	Artifacts      []string `json:"artifacts"`
	Status         string   `json:"status"`
}

func InputSchema() serdejson.Schema {
	return serdejson.Schema{Name: "ProjectInput", Fields: []serdejson.Field{
		{Name: "name", Kind: serdejson.String, Required: true}, {Name: "description", Kind: serdejson.String, Default: true}, {Name: "repo_path", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "goal_md", Kind: serdejson.String, Default: true}, {Name: "instructions_md", Kind: serdejson.String, Default: true}, {Name: "references", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "memory_md", Kind: serdejson.String, Default: true}, {Name: "decisions_md", Kind: serdejson.String, Default: true}, {Name: "artifacts", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "status", Kind: serdejson.String, Default: true},
	}}
}
func (p *ProjectInput) UnmarshalJSON(raw []byte) error {
	f, e := serdejson.Parse(raw, InputSchema())
	if e != nil {
		return e
	}
	v := ProjectInput{References: []string{}, Artifacts: []string{}, Status: "active"}
	for k, dst := range map[string]any{"name": &v.Name, "description": &v.Description, "repo_path": &v.RepoPath, "goal_md": &v.GoalMD, "instructions_md": &v.InstructionsMD, "references": &v.References, "memory_md": &v.MemoryMD, "decisions_md": &v.DecisionsMD, "artifacts": &v.Artifacts, "status": &v.Status} {
		if b, ok := f[k]; ok {
			if err := json.Unmarshal(b, dst); err != nil {
				return err
			}
		}
	}
	*p = v
	return nil
}
func (p ProjectInput) validate() error {
	invalid := func(s string) error { return core.Error{Kind: core.Invalid, Detail: s} }
	if strings.TrimSpace(p.Name) == "" || len(p.Name) > 200 {
		return invalid("project name must be 1–200 bytes")
	}
	if p.Status != "" && p.Status != "active" && p.Status != "archived" {
		return invalid("project status must be active or archived")
	}
	for _, s := range []string{p.Description, p.GoalMD, p.InstructionsMD, p.MemoryMD, p.DecisionsMD} {
		if len(s) > 32000 {
			return invalid("project text exceeds 32 KB or reference list exceeds 100 entries of 2 KB")
		}
	}
	for _, list := range [][]string{p.References, p.Artifacts} {
		if len(list) > 100 {
			return invalid("project text exceeds 32 KB or reference list exceeds 100 entries of 2 KB")
		}
		for _, s := range list {
			if len(s) > 2000 {
				return invalid("project text exceeds 32 KB or reference list exceeds 100 entries of 2 KB")
			}
		}
	}
	size := len(p.Name) + len(p.Description) + len(p.GoalMD) + len(p.InstructionsMD) + len(p.MemoryMD) + len(p.DecisionsMD)
	if p.RepoPath != nil {
		size += len(*p.RepoPath)
	}
	for _, list := range [][]string{p.References, p.Artifacts} {
		for _, s := range list {
			size += len(s)
		}
	}
	if size > 64*1024 || p.RepoPath != nil && len(*p.RepoPath) > 2000 {
		return invalid("project context must fit within 64 KB; use references for longer documents (repository path max 2 KB)")
	}
	return nil
}
