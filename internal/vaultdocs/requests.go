package vaultdocs

import (
	"otto/internal/serdejson"
)

var agentRequestSchema = serdejson.Schema{Name: "AgentReq", Fields: []serdejson.Field{{Name: "provider", Kind: serdejson.String, Required: true}, {Name: "model", Kind: serdejson.String, Nullable: true, Default: true}}}
var summarizerRequestSchema = serdejson.Schema{Name: "SummarizerReq", Fields: []serdejson.Field{{Name: "provider", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "model", Kind: serdejson.String, Nullable: true, Default: true}}}
var reviewerRequestSchema = serdejson.Schema{Name: "ReviewerReq", Fields: []serdejson.Field{{Name: "provider", Kind: serdejson.String, Required: true}, {Name: "model", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "skill", Kind: serdejson.String, Default: true}, {Name: "focus", Kind: serdejson.String, Nullable: true, Default: true}}}
var reviewRequestSchema = serdejson.Schema{Name: "ReviewReq", Fields: []serdejson.Field{{Name: "reviewers", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &reviewerRequestSchema}}, {Name: "max_iterations", Kind: serdejson.Uint8, Default: true}}}
var runRequestSchema = serdejson.Schema{Name: "RunReq", Fields: []serdejson.Field{{Name: "prompt", Kind: serdejson.String, Required: true}, {Name: "target_dir", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "agents", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &agentRequestSchema}}, {Name: "summarizer", Kind: serdejson.Struct, Nullable: true, Default: true, Schema: &summarizerRequestSchema}, {Name: "skills", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.String}}, {Name: "review", Kind: serdejson.Struct, Nullable: true, Default: true, Schema: &reviewRequestSchema}}}
var refineRequestSchema = serdejson.Schema{Name: "RefineReq", Fields: []serdejson.Field{{Name: "path", Kind: serdejson.String, Required: true}, {Name: "prompt", Kind: serdejson.String, Required: true}, {Name: "provider", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "model", Kind: serdejson.String, Nullable: true, Default: true}}}

func (p *ReviewerRequest) UnmarshalJSON(raw []byte) error {
	type alias ReviewerRequest
	v := alias{Skill: "vault-docs-review"}
	if e := sourceDecode(raw, reviewerRequestSchema, &v); e != nil {
		return e
	}
	*p = ReviewerRequest(v)
	return nil
}
func (p *ReviewRequest) UnmarshalJSON(raw []byte) error {
	type alias ReviewRequest
	v := alias{MaxIterations: 3}
	if e := sourceDecode(raw, reviewRequestSchema, &v); e != nil {
		return e
	}
	*p = ReviewRequest(v)
	return nil
}
func DecodeRunRequest(raw []byte) (RunRequest, error) {
	v := RunRequest{Skills: []string{}}
	e := sourceDecode(raw, runRequestSchema, &v)
	return v, e
}
func DecodeRefineRequest(raw []byte) (RefineRequest, error) {
	var v RefineRequest
	e := sourceDecode(raw, refineRequestSchema, &v)
	return v, e
}
