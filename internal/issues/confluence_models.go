// Source response DTO Serde acceptance, including flattened map visitors.
package issues

import (
	"encoding/json"
	"otto/internal/serdejson"
)

func sourceConfluenceSpaceSchema() serdejson.Schema {
	return serdejson.Schema{Name: "ConfluenceSpace", Fields: []serdejson.Field{
		{Name: "key", Kind: serdejson.String, Required: true},
		{Name: "name", Kind: serdejson.String, Required: true},
	}}
}
func (v *ConfluenceSpace) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, sourceConfluenceSpaceSchema())
	if e != nil {
		return e
	}
	var next ConfluenceSpace
	if b, ok := fields["key"]; ok {
		if e := json.Unmarshal(b, &next.Key); e != nil {
			return e
		}
	}
	if b, ok := fields["name"]; ok {
		if e := json.Unmarshal(b, &next.Name); e != nil {
			return e
		}
	}
	*v = next
	return nil
}
func sourceConfluencePageSummarySchema() serdejson.Schema {
	return serdejson.Schema{Name: "ConfluencePageSummary", Fields: []serdejson.Field{
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "title", Kind: serdejson.String, Required: true},
		{Name: "space_key", Kind: serdejson.String, Required: true},
		{Name: "url", Kind: serdejson.String, Required: true},
	}}
}
func (v *ConfluencePageSummary) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, sourceConfluencePageSummarySchema())
	if e != nil {
		return e
	}
	var next ConfluencePageSummary
	if b, ok := fields["id"]; ok {
		if e := json.Unmarshal(b, &next.ID); e != nil {
			return e
		}
	}
	if b, ok := fields["title"]; ok {
		if e := json.Unmarshal(b, &next.Title); e != nil {
			return e
		}
	}
	if b, ok := fields["space_key"]; ok {
		if e := json.Unmarshal(b, &next.SpaceKey); e != nil {
			return e
		}
	}
	if b, ok := fields["url"]; ok {
		if e := json.Unmarshal(b, &next.URL); e != nil {
			return e
		}
	}
	*v = next
	return nil
}
func sourcePageCommentSchema() serdejson.Schema {
	return serdejson.Schema{Name: "PageComment", Fields: []serdejson.Field{
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "author", Kind: serdejson.String, Required: true},
		{Name: "body_md", Kind: serdejson.String, Required: true},
		{Name: "created", Kind: serdejson.String, Required: true},
	}}
}
func (v *PageComment) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, sourcePageCommentSchema())
	if e != nil {
		return e
	}
	var next PageComment
	if b, ok := fields["id"]; ok {
		if e := json.Unmarshal(b, &next.ID); e != nil {
			return e
		}
	}
	if b, ok := fields["author"]; ok {
		if e := json.Unmarshal(b, &next.Author); e != nil {
			return e
		}
	}
	if b, ok := fields["body_md"]; ok {
		if e := json.Unmarshal(b, &next.BodyMD); e != nil {
			return e
		}
	}
	if b, ok := fields["created"]; ok {
		if e := json.Unmarshal(b, &next.Created); e != nil {
			return e
		}
	}
	*v = next
	return nil
}
func sourceCommentRefSchema() serdejson.Schema {
	return serdejson.Schema{Name: "CommentRef", Fields: []serdejson.Field{
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "url", Kind: serdejson.String, Nullable: true},
	}}
}
func (v *CommentRef) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, sourceCommentRefSchema())
	if e != nil {
		return e
	}
	var next CommentRef
	if b, ok := fields["id"]; ok {
		if e := json.Unmarshal(b, &next.ID); e != nil {
			return e
		}
	}
	if b, ok := fields["url"]; ok {
		if e := json.Unmarshal(b, &next.URL); e != nil {
			return e
		}
	}
	*v = next
	return nil
}
func sourceConfluencePageRespSchema() serdejson.Schema {
	return serdejson.Schema{Name: "ConfluencePageResp", Fields: []serdejson.Field{
		{Name: "id", Kind: serdejson.String, Required: true},
		{Name: "title", Kind: serdejson.String, Required: true},
		{Name: "space_key", Kind: serdejson.String, Required: true},
		{Name: "url", Kind: serdejson.String, Required: true},
		{Name: "version", Kind: serdejson.Int64, Required: true},
		{Name: "body_md", Kind: serdejson.String, Required: true},
	}}
}
func (v *ConfluencePageResp) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, sourceConfluencePageRespSchema())
	if e != nil {
		return e
	}
	var next ConfluencePageResp
	if b, ok := fields["id"]; ok {
		if e := json.Unmarshal(b, &next.ID); e != nil {
			return e
		}
	}
	if b, ok := fields["title"]; ok {
		if e := json.Unmarshal(b, &next.Title); e != nil {
			return e
		}
	}
	if b, ok := fields["space_key"]; ok {
		if e := json.Unmarshal(b, &next.SpaceKey); e != nil {
			return e
		}
	}
	if b, ok := fields["url"]; ok {
		if e := json.Unmarshal(b, &next.URL); e != nil {
			return e
		}
	}
	if b, ok := fields["version"]; ok {
		if e := json.Unmarshal(b, &next.Version); e != nil {
			return e
		}
	}
	if b, ok := fields["body_md"]; ok {
		if e := json.Unmarshal(b, &next.BodyMD); e != nil {
			return e
		}
	}
	*v = next
	return nil
}
func sourceVerificationCheckSchema() serdejson.Schema {
	return serdejson.Schema{Name: "VerificationCheck", Fields: []serdejson.Field{
		{Name: "name", Kind: serdejson.String, Required: true},
		{Name: "ok", Kind: serdejson.Bool, Required: true},
		{Name: "detail", Kind: serdejson.String, Required: true},
	}}
}
func (v *VerificationCheck) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, sourceVerificationCheckSchema())
	if e != nil {
		return e
	}
	var next VerificationCheck
	if b, ok := fields["name"]; ok {
		if e := json.Unmarshal(b, &next.Name); e != nil {
			return e
		}
	}
	if b, ok := fields["ok"]; ok {
		if e := json.Unmarshal(b, &next.OK); e != nil {
			return e
		}
	}
	if b, ok := fields["detail"]; ok {
		if e := json.Unmarshal(b, &next.Detail); e != nil {
			return e
		}
	}
	*v = next
	return nil
}
func sourceIssueVerificationSchema() serdejson.Schema {
	return serdejson.Schema{Name: "IssueVerification", Fields: []serdejson.Field{
		{Name: "ok", Kind: serdejson.Bool, Required: true},
		{Name: "checks", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: issueSchemaPtr(sourceVerificationCheckSchema())}},
	}}
}
func (v *IssueVerification) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, sourceIssueVerificationSchema())
	if e != nil {
		return e
	}
	var next IssueVerification
	if b, ok := fields["ok"]; ok {
		if e := json.Unmarshal(b, &next.OK); e != nil {
			return e
		}
	}
	if b, ok := fields["checks"]; ok {
		if e := json.Unmarshal(b, &next.Checks); e != nil {
			return e
		}
	}
	*v = next
	return nil
}
func sourceCreateIssueRespSchema() serdejson.Schema {
	return serdejson.Schema{Name: "CreateIssueResp", Fields: []serdejson.Field{
		{Name: "key", Kind: serdejson.String, Required: true},
		{Name: "url", Kind: serdejson.String, Required: true},
		{Name: "verification", Kind: serdejson.Struct, Nullable: true, Default: true, Schema: issueSchemaPtr(sourceIssueVerificationSchema())},
	}}
}
func (v *CreateIssueResp) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, sourceCreateIssueRespSchema())
	if e != nil {
		return e
	}
	var next CreateIssueResp
	if b, ok := fields["key"]; ok {
		if e := json.Unmarshal(b, &next.Key); e != nil {
			return e
		}
	}
	if b, ok := fields["url"]; ok {
		if e := json.Unmarshal(b, &next.URL); e != nil {
			return e
		}
	}
	if b, ok := fields["verification"]; ok {
		if e := json.Unmarshal(b, &next.Verification); e != nil {
			return e
		}
	}
	*v = next
	return nil
}
func (v *PageWriteResp) UnmarshalJSON(raw []byte) error {
	schema := serdejson.Schema{Name: "PageWriteResp", Fields: []serdejson.Field{{Name: "verification", Kind: serdejson.Struct, Required: true, Schema: issueSchemaPtr(sourceIssueVerificationSchema())}}, Flatten: issueSchemaPtr(sourceConfluencePageRespSchema())}
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return e
	}
	var next PageWriteResp
	if b, ok := fields["id"]; ok {
		if e := json.Unmarshal(b, &next.ID); e != nil {
			return e
		}
	}
	if b, ok := fields["title"]; ok {
		if e := json.Unmarshal(b, &next.Title); e != nil {
			return e
		}
	}
	if b, ok := fields["space_key"]; ok {
		if e := json.Unmarshal(b, &next.SpaceKey); e != nil {
			return e
		}
	}
	if b, ok := fields["url"]; ok {
		if e := json.Unmarshal(b, &next.URL); e != nil {
			return e
		}
	}
	if b, ok := fields["version"]; ok {
		if e := json.Unmarshal(b, &next.Version); e != nil {
			return e
		}
	}
	if b, ok := fields["body_md"]; ok {
		if e := json.Unmarshal(b, &next.BodyMD); e != nil {
			return e
		}
	}
	if e := json.Unmarshal(fields["verification"], &next.Verification); e != nil {
		return e
	}
	*v = next
	return nil
}
func (v *CommentWriteResp) UnmarshalJSON(raw []byte) error {
	schema := serdejson.Schema{Name: "CommentWriteResp", Fields: []serdejson.Field{{Name: "verification", Kind: serdejson.Struct, Required: true, Schema: issueSchemaPtr(sourceIssueVerificationSchema())}}, Flatten: issueSchemaPtr(sourceCommentRefSchema())}
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return e
	}
	var next CommentWriteResp
	if b, ok := fields["id"]; ok {
		if e := json.Unmarshal(b, &next.ID); e != nil {
			return e
		}
	}
	if b, ok := fields["url"]; ok {
		if e := json.Unmarshal(b, &next.URL); e != nil {
			return e
		}
	}
	if e := json.Unmarshal(fields["verification"], &next.Verification); e != nil {
		return e
	}
	*v = next
	return nil
}
func issueSchemaPtr(s serdejson.Schema) *serdejson.Schema { return &s }
func (v IssueVerification) MarshalJSON() ([]byte, error) {
	type wire IssueVerification
	if v.Checks == nil {
		v.Checks = []VerificationCheck{}
	}
	return json.Marshal(wire(v))
}
