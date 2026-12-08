// Source types.rs request DTOs. Defaults, struct/sequence decoding and typed
// rejection are validated through the existing source-Serde schema parser.
package mcp

import (
	"bytes"
	"encoding/json"
	"otto/internal/mcp/valuejson"
	"otto/internal/serdejson"
)

type CreateServerReq struct {
	Name               string            `json:"name"`
	Transport          string            `json:"transport"`
	Command            string            `json:"command"`
	Args               []string          `json:"args"`
	Env                map[string]string `json:"env"`
	URL                *string           `json:"url"`
	Description        *string           `json:"description"`
	Headers            map[string]string `json:"headers"`
	SecretEnv          map[string]string `json:"secret_env"`
	SecretHeaders      map[string]string `json:"secret_headers"`
	InjectionRisk      string            `json:"injection_risk"`
	DefaultToolAccess  string            `json:"default_tool_access"`
	Enabled            bool              `json:"enabled"`
	AllWorkspaces      bool              `json:"all_workspaces"`
	SharedWorkspaceIDs []string          `json:"shared_workspace_ids"`
}

type UpdateServerReq struct {
	Name              *string            `json:"name"`
	Description       *string            `json:"description"`
	Command           *string            `json:"command"`
	Args              *[]string          `json:"args"`
	Env               *map[string]string `json:"env"`
	URL               *string            `json:"url"`
	Headers           *map[string]string `json:"headers"`
	SecretEnv         *map[string]string `json:"secret_env"`
	SecretHeaders     *map[string]string `json:"secret_headers"`
	InjectionRisk     *string            `json:"injection_risk"`
	DefaultToolAccess *string            `json:"default_tool_access"`
	Enabled           *bool              `json:"enabled"`

	Runs               *string   `json:"runs"`
	AllWorkspaces      *bool     `json:"all_workspaces"`
	SharedWorkspaceIDs *[]string `json:"shared_workspace_ids"`
}

type PatchToolReq struct {
	Enabled         *bool   `json:"enabled"`
	RequireApproval *bool   `json:"require_approval"`
	RiskLabel       *string `json:"risk_label"`
	InjectionRisk   *string `json:"injection_risk"`
}

type AllowlistEntryReq struct {
	ServerID string  `json:"server_id"`
	ToolName *string `json:"tool_name"`
	Mode     string  `json:"mode"`
}

type SetAllowlistReq struct {
	Entries []AllowlistEntryReq `json:"entries"`
}

type CreatePolicyReq struct {
	WorkspaceID *string `json:"workspace_id"`
	Name        string  `json:"name"`
	Enabled     bool    `json:"enabled"`
	Priority    int64   `json:"priority"`
	MatchJSON   any     `json:"match"`
	Effect      string  `json:"effect"`
	Reason      *string `json:"reason"`
}

type UpdatePolicyReq struct {
	Name      *string `json:"name"`
	Enabled   *bool   `json:"enabled"`
	Priority  *int64  `json:"priority"`
	MatchJSON *any    `json:"match"`
	Effect    *string `json:"effect"`
	Reason    *string `json:"reason"`
}

type ImportPoliciesReq struct {
	Policies []CreatePolicyReq `json:"policies"`
	Replace  bool              `json:"replace"`
}

type EvaluateReq struct {
	ServerID    string  `json:"server_id"`
	Tool        string  `json:"tool"`
	WorkspaceID *string `json:"workspace_id"`
	Arguments   any     `json:"arguments"`
}

type InvokeReq struct {
	Arguments   any     `json:"arguments"`
	DryRun      bool    `json:"dry_run"`
	WorkspaceID *string `json:"workspace_id"`
}

type DecideReq struct {
	Approved bool    `json:"approved"`
	Note     *string `json:"note"`
}

var CreateServerReqSchema = serdejson.Schema{Name: "CreateServerReq", Fields: []serdejson.Field{{Name: "name", Kind: serdejson.String, Required: true}, {Name: "transport", Kind: serdejson.String, Default: true}, {Name: "command", Kind: serdejson.String, Default: true}, {Name: "args", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "env", Kind: serdejson.Value, Default: true, Validate: validateRequestStringMap}, {Name: "url", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "description", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "headers", Kind: serdejson.Value, Default: true, Validate: validateRequestStringMap}, {Name: "secret_env", Kind: serdejson.Value, Default: true, Validate: validateRequestStringMap}, {Name: "secret_headers", Kind: serdejson.Value, Default: true, Validate: validateRequestStringMap}, {Name: "injection_risk", Kind: serdejson.String, Default: true}, {Name: "default_tool_access", Kind: serdejson.String, Default: true}, {Name: "enabled", Kind: serdejson.Bool, Default: true}, {Name: "all_workspaces", Kind: serdejson.Bool, Default: true},
	{Name: "shared_workspace_ids", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}}}

func (r *CreateServerReq) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, CreateServerReqSchema)
	if err != nil {
		return err
	}
	v := CreateServerReq{Transport: "stdio", Args: []string{}, Env: map[string]string{}, Headers: map[string]string{}, SecretEnv: map[string]string{}, SecretHeaders: map[string]string{}, InjectionRisk: "medium", DefaultToolAccess: "allow"}
	if raw, ok := fields["name"]; ok {
		if err := json.Unmarshal(raw, &v.Name); err != nil {
			return err
		}
	}
	if raw, ok := fields["transport"]; ok {
		if err := json.Unmarshal(raw, &v.Transport); err != nil {
			return err
		}
	}
	if raw, ok := fields["command"]; ok {
		if err := json.Unmarshal(raw, &v.Command); err != nil {
			return err
		}
	}
	if raw, ok := fields["args"]; ok {
		if err := json.Unmarshal(raw, &v.Args); err != nil {
			return err
		}
	}
	if raw, ok := fields["env"]; ok {
		if err := json.Unmarshal(raw, &v.Env); err != nil {
			return err
		}
	}
	if raw, ok := fields["url"]; ok {
		if err := json.Unmarshal(raw, &v.URL); err != nil {
			return err
		}
	}
	if raw, ok := fields["description"]; ok {
		if err := json.Unmarshal(raw, &v.Description); err != nil {
			return err
		}
	}
	if raw, ok := fields["headers"]; ok {
		if err := json.Unmarshal(raw, &v.Headers); err != nil {
			return err
		}
	}
	if raw, ok := fields["secret_env"]; ok {
		if err := json.Unmarshal(raw, &v.SecretEnv); err != nil {
			return err
		}
	}
	if raw, ok := fields["secret_headers"]; ok {
		if err := json.Unmarshal(raw, &v.SecretHeaders); err != nil {
			return err
		}
	}
	if raw, ok := fields["injection_risk"]; ok {
		if err := json.Unmarshal(raw, &v.InjectionRisk); err != nil {
			return err
		}
	}
	if raw, ok := fields["default_tool_access"]; ok {
		if err := json.Unmarshal(raw, &v.DefaultToolAccess); err != nil {
			return err
		}
	}
	if raw, ok := fields["enabled"]; ok {
		if err := json.Unmarshal(raw, &v.Enabled); err != nil {
			return err
		}
	}
	if raw, ok := fields["all_workspaces"]; ok {
		if err := json.Unmarshal(raw, &v.AllWorkspaces); err != nil {
			return err
		}
	}
	if raw, ok := fields["shared_workspace_ids"]; ok {
		if err := json.Unmarshal(raw, &v.SharedWorkspaceIDs); err != nil {
			return err
		}
	}
	*r = v
	return nil
}

var UpdateServerReqSchema = serdejson.Schema{Name: "UpdateServerReq", Fields: []serdejson.Field{{Name: "name", Kind: serdejson.String, Nullable: true}, {Name: "description", Kind: serdejson.String, Nullable: true}, {Name: "command", Kind: serdejson.String, Nullable: true}, {Name: "args", Kind: serdejson.Array, Nullable: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "env", Kind: serdejson.Value, Nullable: true, Validate: validateRequestStringMap}, {Name: "url", Kind: serdejson.String, Nullable: true}, {Name: "headers", Kind: serdejson.Value, Nullable: true, Validate: validateRequestStringMap}, {Name: "secret_env", Kind: serdejson.Value, Nullable: true, Validate: validateRequestStringMap}, {Name: "secret_headers", Kind: serdejson.Value, Nullable: true, Validate: validateRequestStringMap}, {Name: "injection_risk", Kind: serdejson.String, Nullable: true}, {Name: "default_tool_access", Kind: serdejson.String, Nullable: true}, {Name: "enabled", Kind: serdejson.Bool, Nullable: true}, {Name: "runs", Kind: serdejson.String, Nullable: true}, {Name: "all_workspaces", Kind: serdejson.Bool, Nullable: true}, {Name: "shared_workspace_ids", Kind: serdejson.Array, Nullable: true, Element: &serdejson.Field{Kind: serdejson.String}}}}

func (r *UpdateServerReq) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, UpdateServerReqSchema)
	if err != nil {
		return err
	}
	v := UpdateServerReq{}
	if raw, ok := fields["name"]; ok {
		if err := json.Unmarshal(raw, &v.Name); err != nil {
			return err
		}
	}
	if raw, ok := fields["description"]; ok {
		if err := json.Unmarshal(raw, &v.Description); err != nil {
			return err
		}
	}
	if raw, ok := fields["command"]; ok {
		if err := json.Unmarshal(raw, &v.Command); err != nil {
			return err
		}
	}
	if raw, ok := fields["args"]; ok {
		if err := json.Unmarshal(raw, &v.Args); err != nil {
			return err
		}
	}
	if raw, ok := fields["env"]; ok {
		if err := json.Unmarshal(raw, &v.Env); err != nil {
			return err
		}
	}
	if raw, ok := fields["url"]; ok {
		if err := json.Unmarshal(raw, &v.URL); err != nil {
			return err
		}
	}
	if raw, ok := fields["headers"]; ok {
		if err := json.Unmarshal(raw, &v.Headers); err != nil {
			return err
		}
	}
	if raw, ok := fields["secret_env"]; ok {
		if err := json.Unmarshal(raw, &v.SecretEnv); err != nil {
			return err
		}
	}
	if raw, ok := fields["secret_headers"]; ok {
		if err := json.Unmarshal(raw, &v.SecretHeaders); err != nil {
			return err
		}
	}
	if raw, ok := fields["injection_risk"]; ok {
		if err := json.Unmarshal(raw, &v.InjectionRisk); err != nil {
			return err
		}
	}
	if raw, ok := fields["default_tool_access"]; ok {
		if err := json.Unmarshal(raw, &v.DefaultToolAccess); err != nil {
			return err
		}
	}
	if raw, ok := fields["enabled"]; ok {
		if err := json.Unmarshal(raw, &v.Enabled); err != nil {
			return err
		}
	}
	if raw, ok := fields["runs"]; ok {
		if err := json.Unmarshal(raw, &v.Runs); err != nil {
			return err
		}
	}
	if raw, ok := fields["all_workspaces"]; ok {
		if err := json.Unmarshal(raw, &v.AllWorkspaces); err != nil {
			return err
		}
	}
	if raw, ok := fields["shared_workspace_ids"]; ok {
		if err := json.Unmarshal(raw, &v.SharedWorkspaceIDs); err != nil {
			return err
		}
	}
	*r = v
	return nil
}

var PatchToolReqSchema = serdejson.Schema{Name: "PatchToolReq", Fields: []serdejson.Field{{Name: "enabled", Kind: serdejson.Bool, Nullable: true}, {Name: "require_approval", Kind: serdejson.Bool, Nullable: true}, {Name: "risk_label", Kind: serdejson.String, Nullable: true}, {Name: "injection_risk", Kind: serdejson.String, Nullable: true}}}

func (r *PatchToolReq) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, PatchToolReqSchema)
	if err != nil {
		return err
	}
	v := PatchToolReq{}
	if raw, ok := fields["enabled"]; ok {
		if err := json.Unmarshal(raw, &v.Enabled); err != nil {
			return err
		}
	}
	if raw, ok := fields["require_approval"]; ok {
		if err := json.Unmarshal(raw, &v.RequireApproval); err != nil {
			return err
		}
	}
	if raw, ok := fields["risk_label"]; ok {
		if err := json.Unmarshal(raw, &v.RiskLabel); err != nil {
			return err
		}
	}
	if raw, ok := fields["injection_risk"]; ok {
		if err := json.Unmarshal(raw, &v.InjectionRisk); err != nil {
			return err
		}
	}
	*r = v
	return nil
}

var AllowlistEntryReqSchema = serdejson.Schema{Name: "AllowlistEntryReq", Fields: []serdejson.Field{{Name: "server_id", Kind: serdejson.String, Required: true}, {Name: "tool_name", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "mode", Kind: serdejson.String, Required: true}}}

func (r *AllowlistEntryReq) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, AllowlistEntryReqSchema)
	if err != nil {
		return err
	}
	v := AllowlistEntryReq{}
	if raw, ok := fields["server_id"]; ok {
		if err := json.Unmarshal(raw, &v.ServerID); err != nil {
			return err
		}
	}
	if raw, ok := fields["tool_name"]; ok {
		if err := json.Unmarshal(raw, &v.ToolName); err != nil {
			return err
		}
	}
	if raw, ok := fields["mode"]; ok {
		if err := json.Unmarshal(raw, &v.Mode); err != nil {
			return err
		}
	}
	*r = v
	return nil
}

var SetAllowlistReqSchema = serdejson.Schema{Name: "SetAllowlistReq", Fields: []serdejson.Field{{Name: "entries", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &AllowlistEntryReqSchema}}}}

func (r *SetAllowlistReq) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, SetAllowlistReqSchema)
	if err != nil {
		return err
	}
	v := SetAllowlistReq{Entries: []AllowlistEntryReq{}}
	if raw, ok := fields["entries"]; ok {
		if err := json.Unmarshal(raw, &v.Entries); err != nil {
			return err
		}
	}
	*r = v
	return nil
}

var CreatePolicyReqSchema = serdejson.Schema{Name: "CreatePolicyReq", Fields: []serdejson.Field{{Name: "workspace_id", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "name", Kind: serdejson.String, Required: true}, {Name: "enabled", Kind: serdejson.Bool, Default: true}, {Name: "priority", Kind: serdejson.Int64, Default: true}, {Name: "match", Kind: serdejson.Value, Default: true}, {Name: "effect", Kind: serdejson.String, Required: true}, {Name: "reason", Kind: serdejson.String, Nullable: true, Default: true}}}

func (r *CreatePolicyReq) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, CreatePolicyReqSchema)
	if err != nil {
		return err
	}
	v := CreatePolicyReq{Enabled: true, Priority: 100}
	if raw, ok := fields["workspace_id"]; ok {
		if err := json.Unmarshal(raw, &v.WorkspaceID); err != nil {
			return err
		}
	}
	if raw, ok := fields["name"]; ok {
		if err := json.Unmarshal(raw, &v.Name); err != nil {
			return err
		}
	}
	if raw, ok := fields["enabled"]; ok {
		if err := json.Unmarshal(raw, &v.Enabled); err != nil {
			return err
		}
	}
	if raw, ok := fields["priority"]; ok {
		if err := json.Unmarshal(raw, &v.Priority); err != nil {
			return err
		}
	}
	if raw, ok := fields["match"]; ok {
		value, err := valuejson.DecodeOrdered(raw)
		if err != nil {
			return err
		}
		v.MatchJSON = value
	}
	if raw, ok := fields["effect"]; ok {
		if err := json.Unmarshal(raw, &v.Effect); err != nil {
			return err
		}
	}
	if raw, ok := fields["reason"]; ok {
		if err := json.Unmarshal(raw, &v.Reason); err != nil {
			return err
		}
	}
	*r = v
	return nil
}

var UpdatePolicyReqSchema = serdejson.Schema{Name: "UpdatePolicyReq", Fields: []serdejson.Field{{Name: "name", Kind: serdejson.String, Nullable: true}, {Name: "enabled", Kind: serdejson.Bool, Nullable: true}, {Name: "priority", Kind: serdejson.Int64, Nullable: true}, {Name: "match", Kind: serdejson.Value, Nullable: true}, {Name: "effect", Kind: serdejson.String, Nullable: true}, {Name: "reason", Kind: serdejson.String, Nullable: true}}}

func (r *UpdatePolicyReq) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, UpdatePolicyReqSchema)
	if err != nil {
		return err
	}
	v := UpdatePolicyReq{}
	if raw, ok := fields["name"]; ok {
		if err := json.Unmarshal(raw, &v.Name); err != nil {
			return err
		}
	}
	if raw, ok := fields["enabled"]; ok {
		if err := json.Unmarshal(raw, &v.Enabled); err != nil {
			return err
		}
	}
	if raw, ok := fields["priority"]; ok {
		if err := json.Unmarshal(raw, &v.Priority); err != nil {
			return err
		}
	}
	if raw, ok := fields["match"]; ok {
		if !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			value, err := valuejson.DecodeOrdered(raw)
			if err != nil {
				return err
			}
			v.MatchJSON = &value
		}
	}
	if raw, ok := fields["effect"]; ok {
		if err := json.Unmarshal(raw, &v.Effect); err != nil {
			return err
		}
	}
	if raw, ok := fields["reason"]; ok {
		if err := json.Unmarshal(raw, &v.Reason); err != nil {
			return err
		}
	}
	*r = v
	return nil
}

var ImportPoliciesReqSchema = serdejson.Schema{Name: "ImportPoliciesReq", Fields: []serdejson.Field{{Name: "policies", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &CreatePolicyReqSchema}}, {Name: "replace", Kind: serdejson.Bool, Default: true}}}

func (r *ImportPoliciesReq) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, ImportPoliciesReqSchema)
	if err != nil {
		return err
	}
	v := ImportPoliciesReq{Policies: []CreatePolicyReq{}}
	if raw, ok := fields["policies"]; ok {
		if err := json.Unmarshal(raw, &v.Policies); err != nil {
			return err
		}
	}
	if raw, ok := fields["replace"]; ok {
		if err := json.Unmarshal(raw, &v.Replace); err != nil {
			return err
		}
	}
	*r = v
	return nil
}

var EvaluateReqSchema = serdejson.Schema{Name: "EvaluateReq", Fields: []serdejson.Field{{Name: "server_id", Kind: serdejson.String, Required: true}, {Name: "tool", Kind: serdejson.String, Required: true}, {Name: "workspace_id", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "arguments", Kind: serdejson.Value, Default: true}}}

func (r *EvaluateReq) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, EvaluateReqSchema)
	if err != nil {
		return err
	}
	v := EvaluateReq{}
	if raw, ok := fields["server_id"]; ok {
		if err := json.Unmarshal(raw, &v.ServerID); err != nil {
			return err
		}
	}
	if raw, ok := fields["tool"]; ok {
		if err := json.Unmarshal(raw, &v.Tool); err != nil {
			return err
		}
	}
	if raw, ok := fields["workspace_id"]; ok {
		if err := json.Unmarshal(raw, &v.WorkspaceID); err != nil {
			return err
		}
	}
	if raw, ok := fields["arguments"]; ok {
		value, err := valuejson.DecodeOrdered(raw)
		if err != nil {
			return err
		}
		v.Arguments = value
	}
	*r = v
	return nil
}

var InvokeReqSchema = serdejson.Schema{Name: "InvokeReq", Fields: []serdejson.Field{{Name: "arguments", Kind: serdejson.Value, Default: true}, {Name: "dry_run", Kind: serdejson.Bool, Default: true}, {Name: "workspace_id", Kind: serdejson.String, Nullable: true, Default: true}}}

func (r *InvokeReq) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, InvokeReqSchema)
	if err != nil {
		return err
	}
	v := InvokeReq{}
	if raw, ok := fields["arguments"]; ok {
		value, err := valuejson.DecodeOrdered(raw)
		if err != nil {
			return err
		}
		v.Arguments = value
	}
	if raw, ok := fields["dry_run"]; ok {
		if err := json.Unmarshal(raw, &v.DryRun); err != nil {
			return err
		}
	}
	if raw, ok := fields["workspace_id"]; ok {
		if err := json.Unmarshal(raw, &v.WorkspaceID); err != nil {
			return err
		}
	}
	*r = v
	return nil
}

var DecideReqSchema = serdejson.Schema{Name: "DecideReq", Fields: []serdejson.Field{{Name: "approved", Kind: serdejson.Bool, Required: true}, {Name: "note", Kind: serdejson.String, Nullable: true, Default: true}}}

func (r *DecideReq) UnmarshalJSON(raw []byte) error {
	fields, err := serdejson.Parse(raw, DecideReqSchema)
	if err != nil {
		return err
	}
	v := DecideReq{}
	if raw, ok := fields["approved"]; ok {
		if err := json.Unmarshal(raw, &v.Approved); err != nil {
			return err
		}
	}
	if raw, ok := fields["note"]; ok {
		if err := json.Unmarshal(raw, &v.Note); err != nil {
			return err
		}
	}
	*r = v
	return nil
}

func validateRequestStringMap(raw json.RawMessage) error { return serdejson.ValidateStringMap(raw) }
