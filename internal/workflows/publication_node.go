package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/expr"
	"otto/internal/issues"
	"otto/internal/orderedjson"
	"otto/internal/product"
)

const workflowPublicationNote = "Connect this preview to Human Approval, then a Product Publish node with dry_run=false. Review the full frozen destination and content in the approval banner."

func publicationValuesEqual(a, b json.RawMessage) bool {
	x, e := orderedjson.Decode(a)
	if e != nil {
		return false
	}
	y, e := orderedjson.Decode(b)
	return e == nil && expr.ValueEqual(x, y)
}
func publicationString(fields map[string]json.RawMessage, key, fallback string) string {
	if value, ok := stringSpec(fields, key); ok {
		return value
	}
	return fallback
}
func publicationOptional(fields map[string]json.RawMessage, key string) *string {
	value, ok := stringSpec(fields, key)
	if !ok || value == "" {
		return nil
	}
	return &value
}

func (s *Service) executePublication(ctx context.Context, runID string, node Node, input json.RawMessage) (json.RawMessage, []string, error) {
	host := s.o.Product
	if host == nil {
		return nil, nil, invalid("unsupported workflow node kind in pure driver: product_publish (actual Product publication host unavailable)")
	}
	run, e := s.o.Store.GetRun(ctx, runID)
	if e != nil {
		return nil, nil, e
	}
	wf, e := s.o.Store.DefinitionForRun(ctx, run)
	if e != nil {
		return nil, nil, e
	}
	user := s.agentActor(ctx, run, wf)
	p := bindingFields(node.Params)
	source := bindingFields(input)
	dry := true
	if value, ok := p["dry_run"]; ok && string(value) != "null" {
		var b bool
		if json.Unmarshal(value, &b) == nil {
			dry = b
		}
	}
	authorize := func(storyID, accountID string) error {
		story, e := host.Repository.GetStory(ctx, storyID)
		if e != nil {
			return e
		}
		if story.WorkspaceID != run.WorkspaceID {
			return core.Error{Kind: core.Forbidden, Detail: "story belongs to another workspace"}
		}
		if e := access.NewRoleChecker(s.o.Store.db).Check(ctx, user, run.WorkspaceID, auth.Editor); e != nil {
			return e
		}
		return host.Service.AuthorizeAccountID(ctx, accountID, user)
	}
	if dry {
		raw, present := p["story_id"]
		if !present {
			raw = source["story_id"]
		}
		storyID, ok := stringSpec(map[string]json.RawMessage{"value": raw}, "value")
		if !ok || storyID == "" {
			return nil, nil, publicationConflict("missing story_id")
		}
		accountID, ok := stringSpec(p, "account_id")
		if !ok {
			return nil, nil, publicationConflict("preview requires account_id and destination")
		}
		if e := authorize(storyID, accountID); e != nil {
			return nil, nil, e
		}
		account, e := issues.NewRepository(s.o.Store.db).GetAccount(ctx, accountID)
		if e != nil {
			return nil, nil, e
		}
		_, body, reviewed, e := host.Service.PublicationSnapshot(ctx, storyID)
		if e != nil {
			return nil, nil, e
		}
		kind := publicationString(p, "kind", "rfc")
		var request any
		switch kind {
		case "jira":
			issue := publicationString(p, "issue_type", "")
			if issue == "" {
				issue = "Story"
			}
			request = product.PublishAsStoryRequest{AccountID: accountID, ProjectKey: publicationString(p, "project_key", ""), IssueType: issue, ReviewedContent: &reviewed, ReviewedAccountURL: &account.BaseURL}
		case "rfc":
			request = product.PublishAsRFCRequest{AccountID: accountID, SpaceKey: publicationString(p, "space_key", ""), ParentID: publicationOptional(p, "parent_id"), Title: publicationOptional(p, "title"), ReviewedContent: &reviewed, ReviewedAccountURL: &account.BaseURL}
		default:
			return nil, nil, publicationConflict("kind must be jira or rfc")
		}
		preview := WorkflowPublicationPreview{StoryID: storyID, Kind: kind, Request: encodeRaw(request), BodyMD: body, AccountLabel: account.Label, AccountURL: account.BaseURL}
		rawPreview := encodeRaw(preview)
		if _, e := ParseWorkflowPublicationPreview(rawPreview); e != nil {
			return nil, nil, e
		}
		return encodeRaw(map[string]any{"story_id": storyID, "kind": kind, "dry_run": true, "publication_preview": preview, "note": workflowPublicationNote}), []string{"product_publish: preview ready for human review"}, nil
	}
	value, present := source["publication_preview"]
	if !present {
		return nil, nil, publicationConflict("missing approved publication preview")
	}
	preview, e := ParseWorkflowPublicationPreview(value)
	if e != nil {
		return nil, nil, e
	}
	gateID, ok := stringSpec(source, "approval_node_id")
	if !ok {
		return nil, nil, publicationConflict("missing approval node")
	}
	sameGate := false
	for _, candidate := range wf.Graph.Nodes {
		if candidate.ID == gateID && candidate.Kind == "human_approval" {
			sameGate = true
			break
		}
	}
	var recorded json.RawMessage
	for _, state := range run.Nodes {
		if state.NodeID == gateID && state.Status == NodeSuccess {
			recorded = state.Output
			break
		}
	}
	recordedFields := bindingFields(recorded)
	sourceRun, _ := stringSpec(source, "approval_run_id")
	sourceBy, sourceByOK := stringSpec(source, "approved_by")
	recordedRun, _ := stringSpec(recordedFields, "approval_run_id")
	if !sameGate || run.WaitingApproval || run.ApprovedAt == nil || run.ApprovedBy == nil || run.ApprovalNodeID == nil || *run.ApprovalNodeID != gateID || !publicationValuesEqual(source["approved"], json.RawMessage(`true`)) || sourceRun != runID || !sourceByOK || run.ApprovedBy != nil && sourceBy != *run.ApprovedBy || !publicationValuesEqual(recordedFields["publication_preview"], value) || !publicationValuesEqual(recordedFields["approved"], json.RawMessage(`true`)) || recordedRun != runID {
		return nil, nil, publicationConflict("this run has no successful human approval for this exact preview")
	}
	requestFields := bindingFields(preview.Request)
	for _, key := range []string{"story_id", "kind", "account_id", "project_key", "issue_type", "space_key", "parent_id", "title", "reviewed_content", "reviewed_account_url"} {
		configured, present := p[key]
		if !present || publicationValuesEqual(configured, json.RawMessage(`null`)) {
			continue
		}
		if text, ok := stringSpec(p, key); ok && text == "" {
			continue
		}
		expected := requestFields[key]
		if len(expected) == 0 {
			expected = json.RawMessage(`null`)
		}
		if key == "story_id" {
			expected = encodeRaw(preview.StoryID)
		} else if key == "kind" {
			expected = encodeRaw(preview.Kind)
		}
		if !publicationValuesEqual(configured, expected) {
			return nil, nil, publicationConflict("configured " + key + " differs from the approved preview")
		}
	}
	var detail product.ProductStoryDetail
	if preview.Kind == "jira" {
		request, e := product.ParsePublishAsStoryRequest(preview.Request)
		if e != nil {
			return nil, nil, publicationConflict("invalid approved Jira request")
		}
		if e := authorize(preview.StoryID, request.AccountID); e != nil {
			return nil, nil, e
		}
		detail, e = host.Service.PublishAsStoryOwned(ctx, preview.StoryID, request, user.ID)
		if e != nil {
			return nil, nil, e
		}
	} else {
		request, e := product.ParsePublishAsRFCRequest(preview.Request)
		if e != nil {
			return nil, nil, publicationConflict("invalid approved Confluence request")
		}
		if e := authorize(preview.StoryID, request.AccountID); e != nil {
			return nil, nil, e
		}
		detail, e = host.Service.PublishAsRFCOwned(ctx, preview.StoryID, request, user.ID)
		if e != nil {
			return nil, nil, e
		}
	}
	return encodeRaw(map[string]any{"story_id": preview.StoryID, "kind": preview.Kind, "dry_run": false, "detail": detail}), []string{"product_publish: published the approved snapshot"}, nil
}
