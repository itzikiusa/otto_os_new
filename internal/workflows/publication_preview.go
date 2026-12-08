package workflows

import (
	"encoding/json"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/product"
	"otto/internal/proof"
	"otto/internal/serdejson"
)

type WorkflowPublicationPreview struct {
	StoryID      string          `json:"story_id"`
	Kind         string          `json:"kind"`
	Request      json.RawMessage `json:"request"`
	BodyMD       string          `json:"body_md"`
	AccountLabel string          `json:"account_label"`
	AccountURL   string          `json:"account_url"`
}

func publicationConflict(message string) error {
	return core.Error{Kind: core.Conflict, Detail: "product_publish: " + message + ". Connect a preview Product Publish node → Human Approval → live Product Publish, then review again"}
}

var publicationPreviewSchema = serdejson.Schema{Name: "Preview", Fields: []serdejson.Field{
	{Name: "story_id", Kind: serdejson.String, Required: true}, {Name: "kind", Kind: serdejson.String, Required: true}, {Name: "request", Kind: serdejson.Value, Required: true, Nullable: true}, {Name: "body_md", Kind: serdejson.String, Required: true}, {Name: "account_label", Kind: serdejson.String, Required: true}, {Name: "account_url", Kind: serdejson.String, Required: true},
}}

// ParseWorkflowPublicationPreview uses the shared already-materialized Value
// boundary and Product's one typed request parser. No alternate JSON parser or
// destination validator is introduced at the workflow boundary.
func ParseWorkflowPublicationPreview(raw json.RawMessage) (out WorkflowPublicationPreview, err error) {
	value, e := orderedjson.Decode(raw)
	if e != nil {
		return out, publicationConflict("invalid publication preview")
	}
	fields, parseError := serdejson.ParseContentValue(value, publicationPreviewSchema)
	if parseError != nil {
		return out, publicationConflict("invalid publication preview")
	}
	encoded, _ := json.Marshal(fields)
	if e := json.Unmarshal(encoded, &out); e != nil {
		return out, publicationConflict("invalid publication preview")
	}
	if out.StoryID == "" {
		return out, publicationConflict("missing preview story")
	}
	requestFields := bindingFields(out.Request)
	account := ""
	var reviewed *product.ReviewedContent
	switch out.Kind {
	case "jira":
		request, e := product.ParsePublishAsStoryRequest(out.Request)
		if e != nil {
			return out, publicationConflict("invalid Jira destination")
		}
		_, foreign := requestFields["space_key"]
		if request.ProjectKey == "" || request.IssueType == "" || foreign {
			return out, publicationConflict("invalid Jira destination")
		}
		account, reviewed = request.AccountID, request.ReviewedContent
	case "rfc":
		request, e := product.ParsePublishAsRFCRequest(out.Request)
		if e != nil {
			return out, publicationConflict("invalid Confluence destination")
		}
		_, foreign := requestFields["project_key"]
		if request.SpaceKey == "" || foreign {
			return out, publicationConflict("invalid Confluence destination")
		}
		account, reviewed = request.AccountID, request.ReviewedContent
	default:
		return out, publicationConflict("invalid preview mode")
	}
	if account == "" || reviewed == nil || reviewed.BodySHA256 != proof.ContentSHA256(out.BodyMD) {
		return out, publicationConflict("preview body does not match its reviewed identity")
	}
	url, ok := stringSpec(requestFields, "reviewed_account_url")
	if !ok || url != out.AccountURL {
		return out, publicationConflict("preview account destination changed")
	}
	return out, nil
}
