package workflows

import (
	"encoding/json"
	"otto/internal/proof"
	"strings"
	"testing"
)

func workflowSourcePublicationPreview(kind string) json.RawMessage {
	request := map[string]any{"account_id": "account", "reviewed_account_url": "https://actual.fixture.invalid", "reviewed_content": map[string]any{"version_id": "version", "body_sha256": proof.ContentSHA256("Reviewed body\nExact café.  "), "title": "Reviewed title", "source_kind": "draft", "url": ""}}
	if kind == "jira" {
		request["project_key"] = "PRJ"
		request["issue_type"] = "Story"
	} else {
		request["space_key"] = "RFC"
		request["parent_id"] = "42"
		request["title"] = "Reviewed RFC"
	}
	raw, _ := json.Marshal(map[string]any{"story_id": "story", "kind": kind, "request": request, "body_md": "Reviewed body\nExact café.  ", "account_label": "Actual account", "account_url": "https://actual.fixture.invalid"})
	return raw
}
func TestWorkflowPublicationPreviewSourceFrozenIdentityValidation(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"jira", "rfc"} {
		raw := workflowSourcePublicationPreview(kind)
		preview, e := ParseWorkflowPublicationPreview(raw)
		if e != nil || preview.StoryID != "story" || preview.Kind != kind || preview.BodyMD != "Reviewed body\nExact café.  " {
			t.Fatal(preview, e)
		}
		for _, tc := range []struct {
			name   string
			change func(map[string]any)
		}{
			{"empty story", func(p map[string]any) { p["story_id"] = "" }},
			{"wrong kind", func(p map[string]any) { p["kind"] = "other" }},
			{"different body", func(p map[string]any) { p["body_md"] = "changed" }},
			{"different account URL", func(p map[string]any) { p["account_url"] = "https://changed.invalid" }},
			{"empty account", func(p map[string]any) { p["request"].(map[string]any)["account_id"] = "" }},
			{"wrong destination field presence", func(p map[string]any) {
				if kind == "jira" {
					p["request"].(map[string]any)["space_key"] = nil
				} else {
					p["request"].(map[string]any)["project_key"] = false
				}
			}},
			{"missing reviewed", func(p map[string]any) { delete(p["request"].(map[string]any), "reviewed_content") }},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				var value map[string]any
				json.Unmarshal(raw, &value)
				tc.change(value)
				bad, _ := json.Marshal(value)
				_, e := ParseWorkflowPublicationPreview(bad)
				if e == nil || !strings.Contains(e.Error(), "product_publish:") || !strings.Contains(e.Error(), "Connect a preview Product Publish node → Human Approval → live Product Publish") {
					t.Fatal(string(bad), e)
				}
			})
		}
	}
	for _, raw := range []string{`null`, `{}`, `[]`, `{"story_id":5}`, `{"kind":"jira"}`} {
		if _, e := ParseWorkflowPublicationPreview(json.RawMessage(raw)); e == nil {
			t.Fatal(raw)
		}
	}
}
