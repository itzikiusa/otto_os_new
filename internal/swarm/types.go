package swarm

import (
	"encoding/json"
	"otto/internal/serdejson"
	"reflect"
)

// decodeRequest uses the shared source Serde visitor. The final loop preserves
// the explicit-null outer Some of the source double-Option PATCH fields.
func decodeRequest(raw []byte, schema serdejson.Schema, out any) error {
	fields, failure := serdejson.Parse(raw, schema)
	if failure != nil {
		return failure
	}
	// Typed f64 fields must materialize the source parser's number before Go
	// reconstructs the DTO. Value fields deliberately keep their fresh lexical
	// form for the source Value boundary in the service/repository.
	for _, field := range schema.Fields {
		if field.Kind != serdejson.Float64 {
			continue
		}
		if raw, present := fields[field.Name]; present && string(raw) != "null" {
			number, e := serdejson.NormalizeNumber(string(raw))
			if e != nil {
				return e
			}
			fields[field.Name] = json.RawMessage(number)
		}
	}
	encoded, e := json.Marshal(fields)
	if e != nil {
		return e
	}
	if e = json.Unmarshal(encoded, out); e != nil {
		return e
	}
	value := reflect.ValueOf(out).Elem()
	typ := value.Type()
	for i := 0; i < value.NumField(); i++ {
		field := value.Field(i)
		if field.Kind() != reflect.Pointer || field.Type().Elem().Kind() != reflect.Pointer {
			continue
		}
		key := typ.Field(i).Tag.Get("json")
		if v, ok := fields[key]; ok && string(v) == "null" {
			field.Set(reflect.New(field.Type().Elem()))
		}
	}
	return nil
}

type CreateSwarmReq struct {
	Name           string           `json:"name"`
	Description    *string          `json:"description"`
	PresetSlug     *string          `json:"preset_slug"`
	Config         *json.RawMessage `json:"config"`
	MaxTotalRuns   *int64           `json:"max_total_runs"`
	MaxCostUSD     *float64         `json:"max_cost_usd"`
	MaxRuntimeSecs *int64           `json:"max_runtime_secs"`
	MaxAttempts    *int64           `json:"max_attempts"`
}

var CreateSwarmReqSchema = serdejson.Schema{Name: "CreateSwarmReq", Fields: []serdejson.Field{{Name: "name", Kind: serdejson.String, Nullable: false, Required: true, Default: false}, {Name: "description", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "preset_slug", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "config", Kind: serdejson.Value, Nullable: true, Required: false, Default: true}, {Name: "max_total_runs", Kind: serdejson.Int64, Nullable: true, Required: false, Default: true}, {Name: "max_cost_usd", Kind: serdejson.Float64, Nullable: true, Required: false, Default: true}, {Name: "max_runtime_secs", Kind: serdejson.Int64, Nullable: true, Required: false, Default: true}, {Name: "max_attempts", Kind: serdejson.Int64, Nullable: true, Required: false, Default: true}}}

func (v *CreateSwarmReq) UnmarshalJSON(raw []byte) error {
	type plain CreateSwarmReq
	var out plain
	if e := decodeRequest(raw, CreateSwarmReqSchema, &out); e != nil {
		return e
	}
	*v = CreateSwarmReq(out)
	return nil
}

type UpdateSwarmReq struct {
	Name           *string          `json:"name"`
	Description    *string          `json:"description"`
	Status         *string          `json:"status"`
	Config         *json.RawMessage `json:"config"`
	MaxTotalRuns   **int64          `json:"max_total_runs"`
	MaxCostUSD     **float64        `json:"max_cost_usd"`
	MaxRuntimeSecs **int64          `json:"max_runtime_secs"`
	MaxAttempts    *int64           `json:"max_attempts"`
}

var UpdateSwarmReqSchema = serdejson.Schema{Name: "UpdateSwarmReq", Fields: []serdejson.Field{{Name: "name", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "description", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "status", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "config", Kind: serdejson.Value, Nullable: true, Required: false, Default: true}, {Name: "max_total_runs", Kind: serdejson.Int64, Nullable: true, Required: false, Default: true}, {Name: "max_cost_usd", Kind: serdejson.Float64, Nullable: true, Required: false, Default: true}, {Name: "max_runtime_secs", Kind: serdejson.Int64, Nullable: true, Required: false, Default: true}, {Name: "max_attempts", Kind: serdejson.Int64, Nullable: true, Required: false, Default: true}}}

func (v *UpdateSwarmReq) UnmarshalJSON(raw []byte) error {
	type plain UpdateSwarmReq
	var out plain
	if e := decodeRequest(raw, UpdateSwarmReqSchema, &out); e != nil {
		return e
	}
	*v = UpdateSwarmReq(out)
	return nil
}

type CreateAgentReq struct {
	Name           string           `json:"name"`
	Provider       string           `json:"provider"`
	Title          *string          `json:"title"`
	ReportsTo      *string          `json:"reports_to"`
	Model          *string          `json:"model"`
	SoulName       *string          `json:"soul_name"`
	SoulMD         *string          `json:"soul_md"`
	Specialization *string          `json:"specialization"`
	ScopeMD        *string          `json:"scope_md"`
	Skills         *json.RawMessage `json:"skills"`
	Schedule       *json.RawMessage `json:"schedule"`
	CWDMode        *string          `json:"cwd_mode"`
	Avatar         *string          `json:"avatar"`
	OrderIdx       *int64           `json:"order_idx"`
}

var CreateAgentReqSchema = serdejson.Schema{Name: "CreateAgentReq", Fields: []serdejson.Field{{Name: "name", Kind: serdejson.String, Nullable: false, Required: true, Default: false}, {Name: "provider", Kind: serdejson.String, Nullable: false, Required: true, Default: false}, {Name: "title", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "reports_to", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "model", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "soul_name", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "soul_md", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "specialization", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "scope_md", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "skills", Kind: serdejson.Value, Nullable: true, Required: false, Default: true}, {Name: "schedule", Kind: serdejson.Value, Nullable: true, Required: false, Default: true}, {Name: "cwd_mode", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "avatar", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "order_idx", Kind: serdejson.Int64, Nullable: true, Required: false, Default: true}}}

func (v *CreateAgentReq) UnmarshalJSON(raw []byte) error {
	type plain CreateAgentReq
	var out plain
	if e := decodeRequest(raw, CreateAgentReqSchema, &out); e != nil {
		return e
	}
	*v = CreateAgentReq(out)
	return nil
}

type UpdateAgentReq struct {
	Name           *string           `json:"name"`
	Title          *string           `json:"title"`
	ReportsTo      *string           `json:"reports_to"`
	Provider       *string           `json:"provider"`
	Model          *string           `json:"model"`
	SoulName       *string           `json:"soul_name"`
	SoulMD         *string           `json:"soul_md"`
	Specialization *string           `json:"specialization"`
	ScopeMD        *string           `json:"scope_md"`
	Skills         *json.RawMessage  `json:"skills"`
	Schedule       **json.RawMessage `json:"schedule"`
	CWDMode        *string           `json:"cwd_mode"`
	Status         *string           `json:"status"`
	OrderIdx       *int64            `json:"order_idx"`
}

var UpdateAgentReqSchema = serdejson.Schema{Name: "UpdateAgentReq", Fields: []serdejson.Field{{Name: "name", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "title", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "reports_to", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "provider", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "model", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "soul_name", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "soul_md", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "specialization", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "scope_md", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "skills", Kind: serdejson.Value, Nullable: true, Required: false, Default: true}, {Name: "schedule", Kind: serdejson.Value, Nullable: true, Required: false, Default: true}, {Name: "cwd_mode", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "status", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "order_idx", Kind: serdejson.Int64, Nullable: true, Required: false, Default: true}}}

func (v *UpdateAgentReq) UnmarshalJSON(raw []byte) error {
	type plain UpdateAgentReq
	var out plain
	if e := decodeRequest(raw, UpdateAgentReqSchema, &out); e != nil {
		return e
	}
	*v = UpdateAgentReq(out)
	return nil
}

type CreateProjectReq struct {
	Name        string  `json:"name"`
	Description *string `json:"description"`
	RepoPath    *string `json:"repo_path"`
	GoalMD      *string `json:"goal_md"`
}

var CreateProjectReqSchema = serdejson.Schema{Name: "CreateProjectReq", Fields: []serdejson.Field{{Name: "name", Kind: serdejson.String, Nullable: false, Required: true, Default: false}, {Name: "description", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "repo_path", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "goal_md", Kind: serdejson.String, Nullable: true, Required: false, Default: true}}}

func (v *CreateProjectReq) UnmarshalJSON(raw []byte) error {
	type plain CreateProjectReq
	var out plain
	if e := decodeRequest(raw, CreateProjectReqSchema, &out); e != nil {
		return e
	}
	*v = CreateProjectReq(out)
	return nil
}

type UpdateProjectReq struct {
	Name        *string          `json:"name"`
	Description *string          `json:"description"`
	RepoPath    **string         `json:"repo_path"`
	GoalMD      *string          `json:"goal_md"`
	Skills      *json.RawMessage `json:"skills"`
	Status      *string          `json:"status"`
	OrderIdx    *int64           `json:"order_idx"`
}

var UpdateProjectReqSchema = serdejson.Schema{Name: "UpdateProjectReq", Fields: []serdejson.Field{{Name: "name", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "description", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "repo_path", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "goal_md", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "skills", Kind: serdejson.Value, Nullable: true, Required: false, Default: true}, {Name: "status", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "order_idx", Kind: serdejson.Int64, Nullable: true, Required: false, Default: true}}}

func (v *UpdateProjectReq) UnmarshalJSON(raw []byte) error {
	type plain UpdateProjectReq
	var out plain
	if e := decodeRequest(raw, UpdateProjectReqSchema, &out); e != nil {
		return e
	}
	*v = UpdateProjectReq(out)
	return nil
}

type CreateTaskReq struct {
	Title           string           `json:"title"`
	Description     *string          `json:"description"`
	AssigneeAgentID *string          `json:"assignee_agent_id"`
	Status          *string          `json:"status"`
	Priority        *string          `json:"priority"`
	DependsOn       *json.RawMessage `json:"depends_on"`
	Labels          *json.RawMessage `json:"labels"`
	OrderIdx        *int64           `json:"order_idx"`
}

var CreateTaskReqSchema = serdejson.Schema{Name: "CreateTaskReq", Fields: []serdejson.Field{{Name: "title", Kind: serdejson.String, Nullable: false, Required: true, Default: false}, {Name: "description", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "assignee_agent_id", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "status", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "priority", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "depends_on", Kind: serdejson.Value, Nullable: true, Required: false, Default: true}, {Name: "labels", Kind: serdejson.Value, Nullable: true, Required: false, Default: true}, {Name: "order_idx", Kind: serdejson.Int64, Nullable: true, Required: false, Default: true}}}

func (v *CreateTaskReq) UnmarshalJSON(raw []byte) error {
	type plain CreateTaskReq
	var out plain
	if e := decodeRequest(raw, CreateTaskReqSchema, &out); e != nil {
		return e
	}
	*v = CreateTaskReq(out)
	return nil
}

type UpdateTaskReq struct {
	Title           *string          `json:"title"`
	Description     *string          `json:"description"`
	AssigneeAgentID **string         `json:"assignee_agent_id"`
	Status          *string          `json:"status"`
	Priority        *string          `json:"priority"`
	DependsOn       *json.RawMessage `json:"depends_on"`
	Labels          *json.RawMessage `json:"labels"`
	OrderIdx        *int64           `json:"order_idx"`
}

var UpdateTaskReqSchema = serdejson.Schema{Name: "UpdateTaskReq", Fields: []serdejson.Field{{Name: "title", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "description", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "assignee_agent_id", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "status", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "priority", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "depends_on", Kind: serdejson.Value, Nullable: true, Required: false, Default: true}, {Name: "labels", Kind: serdejson.Value, Nullable: true, Required: false, Default: true}, {Name: "order_idx", Kind: serdejson.Int64, Nullable: true, Required: false, Default: true}}}

func (v *UpdateTaskReq) UnmarshalJSON(raw []byte) error {
	type plain UpdateTaskReq
	var out plain
	if e := decodeRequest(raw, UpdateTaskReqSchema, &out); e != nil {
		return e
	}
	*v = UpdateTaskReq(out)
	return nil
}

type PostMessageReq struct {
	ProjectID *string `json:"project_id"`
	TaskID    *string `json:"task_id"`
	ToAgentID *string `json:"to_agent_id"`
	Kind      *string `json:"kind"`
	Body      string  `json:"body"`
}

var PostMessageReqSchema = serdejson.Schema{Name: "PostMessageReq", Fields: []serdejson.Field{{Name: "project_id", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "task_id", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "to_agent_id", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "kind", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "body", Kind: serdejson.String, Nullable: false, Required: true, Default: false}}}

func (v *PostMessageReq) UnmarshalJSON(raw []byte) error {
	type plain PostMessageReq
	var out plain
	if e := decodeRequest(raw, PostMessageReqSchema, &out); e != nil {
		return e
	}
	*v = PostMessageReq(out)
	return nil
}

type RecruitReq struct {
	SwarmID     *string `json:"swarm_id"`
	Role        string  `json:"role"`
	Context     *string `json:"context"`
	NamingTheme *string `json:"naming_theme"`
}

var RecruitReqSchema = serdejson.Schema{Name: "RecruitReq", Fields: []serdejson.Field{{Name: "swarm_id", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "role", Kind: serdejson.String, Nullable: false, Required: true, Default: false}, {Name: "context", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "naming_theme", Kind: serdejson.String, Nullable: true, Required: false, Default: true}}}

func (v *RecruitReq) UnmarshalJSON(raw []byte) error {
	type plain RecruitReq
	var out plain
	if e := decodeRequest(raw, RecruitReqSchema, &out); e != nil {
		return e
	}
	*v = RecruitReq(out)
	return nil
}

type PlanReq struct {
	Provider *string `json:"provider"`
	Model    *string `json:"model"`
}

var PlanReqSchema = serdejson.Schema{Name: "PlanReq", Fields: []serdejson.Field{{Name: "provider", Kind: serdejson.String, Nullable: true, Required: false, Default: true}, {Name: "model", Kind: serdejson.String, Nullable: true, Required: false, Default: true}}}

func (v *PlanReq) UnmarshalJSON(raw []byte) error {
	type plain PlanReq
	var out plain
	if e := decodeRequest(raw, PlanReqSchema, &out); e != nil {
		return e
	}
	*v = PlanReq(out)
	return nil
}

type RunTaskReq struct{}

var RunTaskReqSchema = serdejson.Schema{Name: "RunTaskReq", Fields: []serdejson.Field{}}

func (v *RunTaskReq) UnmarshalJSON(raw []byte) error {
	type plain RunTaskReq
	var out plain
	if e := decodeRequest(raw, RunTaskReqSchema, &out); e != nil {
		return e
	}
	*v = RunTaskReq(out)
	return nil
}
