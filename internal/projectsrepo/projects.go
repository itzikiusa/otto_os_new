// Package projectsrepo provides the source common-project repository.
// The canonical row remains swarm_projects; no execution machinery or I/O is
// inferred from saved repository/reference/artifact strings.
package projectsrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/state"
)

type Project struct {
	ID             string          `json:"id"`
	WorkspaceID    string          `json:"workspace_id"`
	SwarmID        *string         `json:"swarm_id"`
	Name           string          `json:"name"`
	Description    string          `json:"description"`
	RepoPath       *string         `json:"repo_path"`
	GoalMD         string          `json:"goal_md"`
	InstructionsMD string          `json:"instructions_md"`
	References     []string        `json:"references"`
	MemoryMD       string          `json:"memory_md"`
	DecisionsMD    string          `json:"decisions_md"`
	Artifacts      []string        `json:"artifacts"`
	Status         string          `json:"status"`
	ContextVersion int64           `json:"context_version"`
	CreatedBy      string          `json:"created_by"`
	CreatedAt      chronotime.Time `json:"created_at"`
	UpdatedAt      chronotime.Time `json:"updated_at"`
}
type Repository struct{ store *state.Store }

func New(store *state.Store) *Repository { return &Repository{store: store} }
func (r *Repository) UsesStore(store *state.Store) bool {
	return r != nil && store != nil && r.store == store
}

const columns = `id,workspace_id,swarm_id,name,description,repo_path,goal_md,instructions_md,references_json,memory_md,decisions_md,artifacts_json,status,context_version,created_by,created_at,updated_at`

func stringsColumn(raw string) ([]string, error) {
	validated, e := serdejson.ParseField([]byte(raw), serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}})
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "project list: " + e.Plain()}
	}
	var out []string
	if e := json.Unmarshal(validated, &out); e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "project list: " + e.Error()}
	}
	return out, nil
}
func timestamp(raw string) (chronotime.Time, error) {
	v, e := chronotime.ParseRFC3339(raw)
	if e != nil {
		return v, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %s", raw, e)}
	}
	return v, nil
}
func (r *Repository) Get(ctx context.Context, id string) (Project, error) {
	return readProject(r.store.Reader.QueryRowContext(ctx, "SELECT "+columns+" FROM swarm_projects WHERE id=?", id))
}
func readProject(row interface{ Scan(...any) error }) (Project, error) {
	var p Project
	var goal *string
	var refs, artifacts, created, updated string
	e := row.Scan(&p.ID, &p.WorkspaceID, &p.SwarmID, &p.Name, &p.Description, &p.RepoPath, &goal, &p.InstructionsMD, &refs, &p.MemoryMD, &p.DecisionsMD, &artifacts, &p.Status, &p.ContextVersion, &p.CreatedBy, &created, &updated)
	if errors.Is(e, sql.ErrNoRows) {
		return p, core.Error{Kind: core.NotFound, Detail: "project"}
	}
	if e != nil {
		return p, core.Error{Kind: core.Internal, Detail: "project: " + e.Error()}
	}
	if goal != nil {
		p.GoalMD = *goal
	}
	if p.References, e = stringsColumn(refs); e != nil {
		return p, e
	}
	if p.Artifacts, e = stringsColumn(artifacts); e != nil {
		return p, e
	}
	if p.CreatedAt, e = timestamp(created); e != nil {
		return p, e
	}
	p.UpdatedAt, e = timestamp(updated)
	return p, e
}
func (p Project) ContextMarkdown() string {
	out := fmt.Sprintf("# Project: %s\n\nProject ID: %s\nContext version: %d\n", p.Name, p.ID, p.ContextVersion)
	for _, section := range []struct{ label, text string }{{"Description", p.Description}, {"Goal", p.GoalMD}, {"Instructions", p.InstructionsMD}, {"Project memory", p.MemoryMD}, {"Decisions", p.DecisionsMD}} {
		if strings.TrimSpace(section.text) != "" {
			out += fmt.Sprintf("\n## %s\n\n%s\n", section.label, section.text)
		}
	}
	if p.RepoPath != nil {
		out += fmt.Sprintf("\nRepository reference: %s\n", *p.RepoPath)
	}
	for _, section := range []struct {
		label string
		items []string
	}{{"References", p.References}, {"Artifacts", p.Artifacts}} {
		if len(section.items) == 0 {
			continue
		}
		out += "\n## " + section.label + "\n"
		for _, item := range section.items {
			out += "\n- " + item
		}
		out += "\n"
	}
	if len(out) > 64*1024 {
		end := 64*1024 - 100
		for end > 0 && !utf8.RuneStart(out[end]) {
			end--
		}
		out = out[:end] + "\n\n[Project context shortened; open the project for the full saved content.]\n"
	}
	return out
}
func (r *Repository) Context(ctx context.Context, workspace string, meta json.RawMessage) (*string, error) {
	value, e := orderedjson.DecodeMaterialized(meta)
	if e != nil {
		return nil, core.Error{Kind: core.Invalid, Detail: e.Error()}
	}
	object, ok := value.(*orderedjson.Object)
	if !ok {
		return nil, nil
	}
	id, ok := object.Get("project_id")
	if !ok || id == nil {
		return nil, nil
	}
	name, ok := id.(string)
	if !ok || strings.TrimSpace(name) == "" {
		return nil, core.Error{Kind: core.Invalid, Detail: "project_id must be a nonempty project ID or null"}
	}
	project, e := r.Get(ctx, name)
	if e != nil {
		return nil, e
	}
	if project.WorkspaceID != workspace {
		return nil, core.Error{Kind: core.Forbidden, Detail: "project belongs to a different workspace"}
	}
	text := project.ContextMarkdown()
	return &text, nil
}
