// Package workspaces owns workspace settings, context revisions and membership.
package workspaces

import (
	"bytes"
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/serdejson"
)

const ScratchWorkspaceID = "scratch"

// Role has the source ordering Viewer < Editor < Admin, and serializes using
// the lowercase names stored in SQLite. Zero is a valid Viewer role.
type Role uint8

const (
	Viewer Role = iota
	Editor
	Admin
)

func ParseRole(value string) (Role, bool) {
	switch value {
	case "viewer":
		return Viewer, true
	case "editor":
		return Editor, true
	case "admin":
		return Admin, true
	default:
		return Viewer, false
	}
}

func (r Role) String() string {
	switch r {
	case Viewer:
		return "viewer"
	case Editor:
		return "editor"
	case Admin:
		return "admin"
	default:
		return ""
	}
}

func (r Role) MarshalJSON() ([]byte, error) {
	if r.String() == "" {
		return nil, fmt.Errorf("invalid workspace role %d", r)
	}
	return json.Marshal(r.String())
}

func (r *Role) UnmarshalJSON(raw []byte) error {
	s, e := serdejson.ParseEnum(raw, []string{"viewer", "editor", "admin"})
	if e != nil {
		return e
	}
	v, _ := ParseRole(s)
	*r = v
	return nil
}

// Workspace keeps settings as arbitrary JSON, including values written by
// older/newer features. Numeric settings are decoded with json.Number.
type Workspace struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	RootPath  string          `json:"root_path"`
	Settings  any             `json:"settings"`
	Archived  bool            `json:"archived"`
	CreatedAt chronotime.Time `json:"created_at"`
}

func (w Workspace) IsSystem() bool { return w.ID == ScratchWorkspaceID }

type WorkspaceWithRole struct {
	Workspace
	MyRole Role `json:"my_role"`
}

type Member struct {
	UserID      string `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        Role   `json:"role"`
}

type SetMemberEntry struct {
	UserID string `json:"user_id"`
	Role   Role   `json:"role"`
}

// Nullable distinguishes an omitted field from an explicit null. The source
// context API uses Option<Option<T>> only for skills and soul.
type Nullable[T any] struct {
	Present bool
	Value   *T
}

type UpdateWorkspaceContextReq struct {
	Skills         Nullable[[]string] `json:"-"`
	Soul           Nullable[string]   `json:"-"`
	ExtraContextMD *string            `json:"extra_context_md,omitempty"`
	IncludeMemory  *bool              `json:"include_memory,omitempty"`
	IncludeRepoMap *bool              `json:"include_repo_map,omitempty"`
	GoalMD         *string            `json:"goal_md,omitempty"`
	MemoryMD       *string            `json:"memory_md,omitempty"`
	DecisionsMD    *string            `json:"decisions_md,omitempty"`
	References     *[]string          `json:"references,omitempty"`
	Artifacts      *[]string          `json:"artifacts,omitempty"`
	ContextVersion *int64             `json:"context_version,omitempty"`
}

type contextRequestAlias UpdateWorkspaceContextReq

func (r UpdateWorkspaceContextReq) MarshalJSON() ([]byte, error) {
	base, err := json.Marshal(contextRequestAlias(r))
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(base, &fields); err != nil {
		return nil, err
	}
	if r.Skills.Present {
		fields["skills"], err = json.Marshal(r.Skills.Value)
		if err != nil {
			return nil, err
		}
	}
	if r.Soul.Present {
		fields["soul"], err = json.Marshal(r.Soul.Value)
		if err != nil {
			return nil, err
		}
	}
	for _, name := range []string{"skills", "references", "artifacts"} {
		if string(fields[name]) == "null" {
			switch name {
			case "skills":
				if r.Skills.Value != nil {
					fields[name] = json.RawMessage("[]")
				}
			case "references":
				if r.References != nil {
					fields[name] = json.RawMessage("[]")
				}
			case "artifacts":
				if r.Artifacts != nil {
					fields[name] = json.RawMessage("[]")
				}
			}
		}
	}
	return json.Marshal(fields)
}

func (r *UpdateWorkspaceContextReq) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, contextSchema)
	if e != nil {
		return e
	}
	normalized, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	var alias contextRequestAlias
	if err = json.Unmarshal(normalized, &alias); err != nil {
		return err
	}
	if raw, ok := fields["skills"]; ok {
		alias.Skills.Present = true
		if !isNull(raw) {
			v, err := decodeStringArray(raw)
			if err != nil {
				return err
			}
			alias.Skills.Value = &v
		}
	}
	if raw, ok := fields["soul"]; ok {
		alias.Soul.Present = true
		if !isNull(raw) {
			var v string
			if err = json.Unmarshal(raw, &v); err != nil {
				return err
			}
			alias.Soul.Value = &v
		}
	}
	*r = UpdateWorkspaceContextReq(alias)
	return nil
}

func isNull(raw []byte) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

func decodeStringArray(raw []byte) ([]string, error) {
	var elements []json.RawMessage
	if err := json.Unmarshal(raw, &elements); err != nil {
		return nil, err
	}
	values := make([]string, len(elements))
	for i, element := range elements {
		if isNull(element) {
			return nil, fmt.Errorf("array entry must be a string")
		}
		if err := json.Unmarshal(element, &values[i]); err != nil {
			return nil, err
		}
	}
	return values, nil
}
