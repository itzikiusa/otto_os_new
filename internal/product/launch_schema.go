package product

import (
	"encoding/json"
	"otto/internal/serdejson"
)

func launchOption(name string, kind serdejson.Kind) serdejson.Field {
	return serdejson.Field{Name: name, Kind: kind, Nullable: true, Default: true}
}
func writerLaunchSchema(name string) serdejson.Schema {
	return serdejson.Schema{Name: name, Fields: []serdejson.Field{launchOption("provider", serdejson.String), launchOption("model", serdejson.String), launchOption("cwd", serdejson.String), launchOption("focus", serdejson.String)}}
}
func RewriteLaunchRequestSchema() serdejson.Schema { return writerLaunchSchema("RewriteReq") }
func GenerateTestsLaunchRequestSchema() serdejson.Schema {
	return writerLaunchSchema("GenerateTestsReq")
}
func GeneratePlanLaunchRequestSchema() serdejson.Schema {
	return serdejson.Schema{Name: "GeneratePlanReq", Fields: []serdejson.Field{launchOption("provider", serdejson.String), {Name: "providers", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}, launchOption("summarizer_provider", serdejson.String), launchOption("interactive", serdejson.Bool), launchOption("model", serdejson.String), launchOption("cwd", serdejson.String), launchOption("focus", serdejson.String)}}
}
func analyzeAgentSchema() serdejson.Schema {
	return serdejson.Schema{Name: "AnalyzeAgentReq", Fields: []serdejson.Field{{Name: "skill", Kind: serdejson.String, Required: true}, {Name: "name", Kind: serdejson.String, Nullable: true}, {Name: "providers", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "model", Kind: serdejson.String, Nullable: true}}}
}
func AnalyzeLaunchRequestSchema() serdejson.Schema {
	agent := analyzeAgentSchema()
	return serdejson.Schema{Name: "AnalyzeReq", Fields: []serdejson.Field{{Name: "agents", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &agent}}, launchOption("summarizer_provider", serdejson.String), launchOption("cwd", serdejson.String), launchOption("focus", serdejson.String)}}
}
func (a *AnalyzeAgentRequest) UnmarshalJSON(raw []byte) error {
	fields, parseErr := serdejson.Parse(raw, analyzeAgentSchema())
	if parseErr != nil {
		return parseErr
	}
	canonical, e := json.Marshal(fields)
	if e != nil {
		return e
	}
	type alias AnalyzeAgentRequest
	var v alias
	if e = json.Unmarshal(canonical, &v); e != nil {
		return e
	}
	*a = AnalyzeAgentRequest(v)
	return nil
}
