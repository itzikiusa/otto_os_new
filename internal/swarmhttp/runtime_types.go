package swarmhttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"otto/internal/swarmrepo"
	"reflect"
)

func optionalField(name string, kind serdejson.Kind) serdejson.Field {
	return serdejson.Field{Name: name, Kind: kind, Nullable: true, Default: true}
}

var createGoalSchema = func() serdejson.Schema {
	return serdejson.Schema{Name: "CreateGoalReq", Fields: []serdejson.Field{{Name: "title", Kind: serdejson.String, Required: true}, {Name: "description", Kind: serdejson.String, Default: true}, optionalField("metric", serdejson.String), optionalField("comparator", serdejson.String), optionalField("target_value", serdejson.Float64), optionalField("block_value", serdejson.Float64), optionalField("verify_cmd", serdejson.String), optionalField("max_retries", serdejson.Int64), optionalField("blocking", serdejson.Bool), optionalField("order_idx", serdejson.Int64)}}
}()
var updateGoalSchema = func() serdejson.Schema {
	s := createGoalSchema
	s.Name = "UpdateGoalReq"
	s.Fields = append([]serdejson.Field{}, s.Fields...)
	for i := range s.Fields {
		s.Fields[i].Required = false
		s.Fields[i].Nullable = true
		s.Fields[i].Default = true
	}
	return s
}()

type createGoal struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Metric      *string  `json:"metric"`
	Comparator  *string  `json:"comparator"`
	TargetValue *float64 `json:"target_value"`
	BlockValue  *float64 `json:"block_value"`
	VerifyCmd   *string  `json:"verify_cmd"`
	MaxRetries  *int64   `json:"max_retries"`
	Blocking    *bool    `json:"blocking"`
	OrderIdx    *int64   `json:"order_idx"`
}

func (v createGoal) newGoal(swarm, ws, user string, project, task *string) swarmrepo.NewGoal {
	return swarmrepo.NewGoal{SwarmID: swarm, WorkspaceID: ws, ProjectID: project, TaskID: task, CreatedBy: user, Kind: "explicit", Title: v.Title, Description: v.Description, Metric: v.Metric, Comparator: v.Comparator, TargetValue: v.TargetValue, BlockValue: v.BlockValue, VerifyCmd: v.VerifyCmd, MaxRetries: otherwise(v.MaxRetries, 3), Blocking: otherwise(v.Blocking, true), OrderIdx: otherwise(v.OrderIdx, 0)}
}
func otherwise[T any](v *T, fallback T) T {
	if v != nil {
		return *v
	}
	return fallback
}
func pointer[T any](v T) *T { return &v }

// Plain local DTOs use the same visitor and materialize only their typed f64
// fields. Double Option PATCH fields preserve a present JSON null explicitly.
func plainFields[T any](fields map[string]json.RawMessage, schema serdejson.Schema) (T, error) {
	var out T
	for _, f := range schema.Fields {
		if f.Kind == serdejson.Float64 {
			if raw, ok := fields[f.Name]; ok && string(raw) != "null" {
				v, e := serdejson.NormalizeNumber(string(raw))
				if e != nil {
					return out, e
				}
				fields[f.Name] = json.RawMessage(v)
			}
		}
	}
	raw, e := json.Marshal(fields)
	if e != nil {
		return out, e
	}
	if e = json.Unmarshal(raw, &out); e != nil {
		return out, e
	}
	v := reflect.ValueOf(&out).Elem()
	typ := v.Type()
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		if f.Kind() == reflect.Pointer && f.Type().Elem().Kind() == reflect.Pointer {
			if raw, ok := fields[typ.Field(i).Tag.Get("json")]; ok && string(raw) == "null" {
				f.Set(reflect.New(f.Type().Elem()))
			}
		}
	}
	return out, nil
}
func decodePlain[T any](w http.ResponseWriter, r *http.Request, schema serdejson.Schema) (T, error) {
	fields, ok := httpjson.Decode(w, r, schema)
	if !ok {
		var zero T
		return zero, extracted
	}
	return plainFields[T](fields, schema)
}

var createTriggerSchema = serdejson.Schema{Name: "CreateTriggerReq", Fields: []serdejson.Field{{Name: "channel", Kind: serdejson.String, Required: true}, optionalField("match_chat", serdejson.String), optionalField("keyword", serdejson.String), optionalField("repo_path", serdejson.String), optionalField("auto_start", serdejson.Bool), optionalField("reply", serdejson.Bool), optionalField("enabled", serdejson.Bool)}}
var updateTriggerSchema = func() serdejson.Schema {
	s := createTriggerSchema
	s.Name = "UpdateTriggerReq"
	s.Fields = append([]serdejson.Field{}, s.Fields...)
	s.Fields[0] = optionalField("channel", serdejson.String)
	return s
}()

type createTrigger struct {
	Channel   string  `json:"channel"`
	MatchChat *string `json:"match_chat"`
	Keyword   *string `json:"keyword"`
	RepoPath  *string `json:"repo_path"`
	AutoStart *bool   `json:"auto_start"`
	Reply     *bool   `json:"reply"`
	Enabled   *bool   `json:"enabled"`
}
