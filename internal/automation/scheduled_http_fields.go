package automation

import (
	"encoding/json"
	"fmt"
	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/httpjson"
	"strings"
	"time"
)

func invalidTask(s string) error { return core.Error{Kind: core.Invalid, Detail: s} }
func checkTaskProvider(p string) error {
	p = strings.TrimSpace(p)
	for _, c := range p {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return invalidTask(fmt.Sprintf("provider '%s' is not a valid provider name", p))
		}
	}
	return nil
}
func checkTaskSandbox(s string) error {
	if s == "none" || s == "worktree" {
		return nil
	}
	return invalidTask(fmt.Sprintf("sandbox must be none|worktree (got '%s')", s))
}
func checkTaskKind(s string) error {
	if s == "agent_prompt" || s == "workflow" {
		return nil
	}
	return invalidTask(fmt.Sprintf("kind must be agent_prompt|workflow (got '%s')", s))
}
func checkTaskRetries(n int64) error {
	if n >= 0 && n <= 5 {
		return nil
	}
	return invalidTask("max_retries must be 0..=5")
}
func checkTaskTimezone(s string) error {
	v := strings.TrimSpace(s)
	if v == "" {
		return nil
	}
	if v != "Local" && !strings.HasPrefix(v, "/") {
		if _, e := time.LoadLocation(v); e == nil {
			return nil
		}
	}
	return invalidTask(fmt.Sprintf("unknown timezone '%s'", s))
}
func PreviewTaskFireTimes(spec json.RawMessage, tz *time.Location, from chronotime.Time, n int) []string {
	out := []string{}
	for i := 0; i < n; i++ {
		v := cadence.NextRun(spec, from, tz)
		if v == nil {
			break
		}
		out = append(out, v.RFC3339())
		from = *v
	}
	return out
}
func scheduledCreateSchema() httpjson.Schema {
	fields := []httpjson.Field{{Name: "name", Kind: httpjson.String, Required: true}, {Name: "prompt", Kind: httpjson.String, Default: true}, {Name: "enabled", Kind: httpjson.Bool, Default: true}}
	for _, s := range []string{"kind", "skill", "provider", "model", "cwd", "timezone", "workflow_id", "sandbox"} {
		fields = append(fields, httpjson.Field{Name: s, Kind: httpjson.String, Nullable: true, Default: true})
	}
	for _, s := range []string{"schedule", "destination"} {
		fields = append(fields, httpjson.Field{Name: s, Kind: httpjson.Value, Nullable: true, Default: true})
	}
	fields = append(fields, httpjson.Field{Name: "max_retries", Kind: httpjson.Int64, Nullable: true, Default: true})
	for _, s := range []string{"notify_on_change", "attach_proof"} {
		fields = append(fields, httpjson.Field{Name: s, Kind: httpjson.Bool, Nullable: true, Default: true})
	}
	return httpjson.Schema{Name: "CreateReq", Fields: fields}
}
func scheduledUpdateSchema() httpjson.Schema {
	fields := []httpjson.Field{}
	for _, s := range []string{"name", "prompt", "skill", "provider", "model", "cwd", "timezone", "workflow_id", "sandbox"} {
		fields = append(fields, httpjson.Field{Name: s, Kind: httpjson.String, Nullable: true})
	}
	for _, s := range []string{"schedule", "destination"} {
		fields = append(fields, httpjson.Field{Name: s, Kind: httpjson.Value, Nullable: true})
	}
	fields = append(fields, httpjson.Field{Name: "max_retries", Kind: httpjson.Int64, Nullable: true})
	for _, s := range []string{"enabled", "notify_on_change", "attach_proof"} {
		fields = append(fields, httpjson.Field{Name: s, Kind: httpjson.Bool, Nullable: true})
	}
	return httpjson.Schema{Name: "UpdateReq", Fields: fields}
}
func scheduledString(m map[string]json.RawMessage, k, d string) string {
	if s := httpjson.StringField(m, k); s != nil {
		return *s
	}
	return d
}
func scheduledBool(m map[string]json.RawMessage, k string, d bool) bool {
	if b := httpjson.BoolField(m, k); b != nil {
		return *b
	}
	return d
}
func scheduledInt(m map[string]json.RawMessage, k string) *int64 {
	raw, ok := m[k]
	if !ok || string(raw) == "null" {
		return nil
	}
	var n int64
	if json.Unmarshal(raw, &n) != nil {
		return nil
	}
	return &n
}
func scheduledValue(m map[string]json.RawMessage, k string) *json.RawMessage {
	raw, ok := m[k]
	if !ok || string(raw) == "null" {
		return nil
	}
	wire, e := valueWire(raw)
	if e != nil {
		return nil
	}
	v := json.RawMessage(wire)
	return &v
}
func scheduledDoubleOption(m map[string]json.RawMessage, k string) **string {
	if _, ok := m[k]; !ok {
		return nil
	}
	v := httpjson.StringField(m, k)
	return &v
}
func scheduledPatch(m map[string]json.RawMessage) ScheduledTaskPatch {
	return ScheduledTaskPatch{Name: httpjson.StringField(m, "name"), Prompt: httpjson.StringField(m, "prompt"), Skill: scheduledDoubleOption(m, "skill"), Provider: httpjson.StringField(m, "provider"), Model: httpjson.StringField(m, "model"), CWD: httpjson.StringField(m, "cwd"), Schedule: scheduledValue(m, "schedule"), Destination: scheduledValue(m, "destination"), Enabled: httpjson.BoolField(m, "enabled"), Timezone: httpjson.StringField(m, "timezone"), WorkflowID: scheduledDoubleOption(m, "workflow_id"), Sandbox: httpjson.StringField(m, "sandbox"), MaxRetries: scheduledInt(m, "max_retries"), NotifyOnChange: httpjson.BoolField(m, "notify_on_change"), AttachProof: httpjson.BoolField(m, "attach_proof")}
}
func scheduledOwnerChanges(task ScheduledTask, p ScheduledTaskPatch) []string {
	out := []string{}
	diff := func(p *string, s string) bool { return p != nil && *p != s }
	optDiff := func(p **string, s *string) bool {
		return p != nil && ((*p == nil) != (s == nil) || *p != nil && s != nil && **p != *s)
	}
	for _, v := range []struct {
		name      string
		different bool
	}{{"prompt", diff(p.Prompt, task.Prompt)}, {"skill", optDiff(p.Skill, task.Skill)}, {"provider", diff(p.Provider, task.Provider)}, {"model", diff(p.Model, task.Model)}, {"cwd", diff(p.CWD, task.CWD)}, {"destination", p.Destination != nil && !equalJSON(*p.Destination, task.Destination)}, {"workflow", optDiff(p.WorkflowID, task.WorkflowID)}, {"sandbox", diff(p.Sandbox, task.Sandbox)}} {
		if v.different {
			out = append(out, v.name)
		}
	}
	return out
}
