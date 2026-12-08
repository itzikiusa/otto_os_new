package producthttp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"reflect"
	"sync"
	"testing"
)

// Source http.rs reviewed_publish_case; all original preview, mutation,
// no-outbound and exact transport body predicates remain explicit below.
func reviewedPublishCase(t *testing.T, mode, mutation string) {
	t.Helper()
	f := privateFixture(t)
	ctx := context.Background()
	var mu sync.Mutex
	requests := []struct {
		path string
		body map[string]any
	}{}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		requests = append(requests, struct {
			path string
			body map[string]any
		}{r.URL.Path, body})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		fmt.Fprint(w, `{"id":"101","key":"TEST-1","title":"Reviewed title","space":{"key":"TEST"},"version":{"number":1},"_links":{"webui":"/spaces/TEST/pages/101"}}`)
	}))
	defer peer.Close()
	accounts := issues.NewRepository(f.store)
	account, e := accounts.CreateAccount(ctx, issues.NewIssueAccount{UserID: "alice", Provider: issues.Jira, Label: "Isolated publish capture", Email: "test@example.invalid", TokenRef: "publish-test", BaseURL: peer.URL})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.credentials.Put("publish-test", "isolated-test-token"); e != nil {
		t.Fatal(e)
	}
	created, e := f.service.CreateDraft(ctx, "ws", "alice", stringPtr("Reviewed title"))
	if e != nil {
		t.Fatal(e)
	}
	sid := created.Story.ID
	originalBody := "Reviewed body\nSecond line with café."
	saved, e := f.service.UpdateDraftBody(ctx, sid, "Reviewed title", originalBody, "alice")
	if e != nil {
		t.Fatal(e)
	}
	vid := saved.Source.ID
	reference := peer.URL + "/wiki/spaces/TEST/pages/100"
	if _, e = f.repo.UpdateStory(ctx, sid, productrepo.StoryPatch{SourceKind: stringPtr("confluence"), SourceKey: stringPtr("100"), AccountID: &account.ID, URL: &reference}); e != nil {
		t.Fatal(e)
	}
	preview := f.req(t, "alice", "GET", "/api/v1/product/versions/"+vid)
	if preview.Code != 200 {
		t.Fatal(preview.Code, preview.Body.String())
	}
	var version productrepo.ProductStoryVersion
	if e = json.Unmarshal(preview.Body.Bytes(), &version); e != nil {
		t.Fatal(e)
	}
	if version.BodyMD != originalBody {
		t.Fatal("preview differs", version.BodyMD)
	}
	sum := sha256.Sum256([]byte(version.BodyMD))
	reviewed := map[string]any{"version_id": vid, "body_sha256": hex.EncodeToString(sum[:]), "title": "Reviewed title", "source_kind": "confluence", "url": reference}
	switch mutation {
	case "same_version_body":
		if _, e = f.service.UpdateDraftBody(ctx, sid, "Reviewed title", "UNREVIEWED same-ID body", "alice"); e != nil {
			t.Fatal(e)
		}
		rows, e := f.repo.ListVersions(ctx, sid)
		if e != nil {
			t.Fatal(e)
		}
		if rows[0].ID != vid {
			t.Fatal("mutation changed version id", rows)
		}
	case "new_version":
		if _, e = f.repo.AddVersion(ctx, productrepo.NewVersion{StoryID: sid, Kind: "suggested", Title: "Reviewed title", BodyMD: "UNREVIEWED newer version", CreatedBy: "alice"}); e != nil {
			t.Fatal(e)
		}
	case "title":
		if _, e = f.repo.UpdateStory(ctx, sid, productrepo.StoryPatch{Title: stringPtr("UNREVIEWED title")}); e != nil {
			t.Fatal(e)
		}
	case "reference":
		if _, e = f.repo.UpdateStory(ctx, sid, productrepo.StoryPatch{URL: stringPtr(peer.URL + "/UNREVIEWED-reference")}); e != nil {
			t.Fatal(e)
		}
	case "unchanged", "missing_review":
	default:
		t.Fatal("unknown mutation")
	}
	payload := map[string]any{"account_id": account.ID, "project_key": "TEST", "issue_type": "Story", "space_key": "TEST", "parent_id": "42", "reviewed_content": reviewed}
	if mutation == "missing_review" {
		delete(payload, "reviewed_content")
	}
	raw, e := json.Marshal(payload)
	if e != nil {
		t.Fatal(e)
	}
	response := f.body(t, "alice", "POST", "/api/v1/product/stories/"+sid+"/publish-as-"+mode, string(raw), "application/json")
	mu.Lock()
	defer mu.Unlock()
	path := "/rest/api/3/issue"
	if mode == "rfc" {
		path = "/wiki/rest/api/content"
	}
	publications := []map[string]any{}
	for _, r := range requests {
		if r.path == path {
			publications = append(publications, r.body)
		}
	}
	if mutation != "unchanged" {
		if response.Code != 409 {
			t.Fatalf("%s/%s stale review status=%d body=%s", mode, mutation, response.Code, response.Body.String())
		}
		if len(requests) != 0 {
			t.Fatal("reject before any outbound request", requests)
		}
		return
	}
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	if len(publications) != 1 {
		t.Fatal("publication count", len(publications), requests)
	}
	sent := publications[0]
	if mode == "story" {
		fields := sent["fields"].(map[string]any)
		if fields["summary"] != "Reviewed title" {
			t.Fatal(fields)
		}
		adf, e := issues.MarkdownToADF("> RFC: " + reference + "\n\n" + originalBody)
		if e != nil {
			t.Fatal(e)
		}
		b, e := json.Marshal(adf)
		if e != nil {
			t.Fatal(e)
		}
		var want any
		if e = json.Unmarshal(b, &want); e != nil {
			t.Fatal(e)
		}
		if !reflect.DeepEqual(fields["description"], want) {
			t.Fatal("exact reviewed Jira ADF", fields["description"], want)
		}
	} else {
		if sent["title"] != "Reviewed title" {
			t.Fatal(sent)
		}
		storage, e := issues.MarkdownToStorage(originalBody)
		if e != nil {
			t.Fatal(e)
		}
		if sent["body"].(map[string]any)["storage"].(map[string]any)["value"] != storage {
			t.Fatal("exact reviewed storage", sent)
		}
		if sent["ancestors"].([]any)[0].(map[string]any)["id"] != "42" {
			t.Fatal(sent)
		}
	}
}
func stringPtr(v string) *string { return &v }
func TestSourceReviewedJiraSameVersionBody(t *testing.T) {
	t.Parallel()
	reviewedPublishCase(t, "story", "same_version_body")
}
func TestSourceReviewedJiraNewVersion(t *testing.T) { reviewedPublishCase(t, "story", "new_version") }
func TestSourceReviewedJiraTitle(t *testing.T)      { reviewedPublishCase(t, "story", "title") }
func TestSourceReviewedJiraReference(t *testing.T)  { reviewedPublishCase(t, "story", "reference") }
func TestSourceReviewedJiraMissingReview(t *testing.T) {
	t.Parallel()
	reviewedPublishCase(t, "story", "missing_review")
}
func TestSourceReviewedJiraUnchangedPayload(t *testing.T) {
	t.Parallel()
	reviewedPublishCase(t, "story", "unchanged")
}
func TestSourceReviewedConfluenceSameVersionBody(t *testing.T) {
	t.Parallel()
	reviewedPublishCase(t, "rfc", "same_version_body")
}
func TestSourceReviewedConfluenceNewVersion(t *testing.T) {
	t.Parallel()
	reviewedPublishCase(t, "rfc", "new_version")
}
func TestSourceReviewedConfluenceTitle(t *testing.T)     { reviewedPublishCase(t, "rfc", "title") }
func TestSourceReviewedConfluenceReference(t *testing.T) { reviewedPublishCase(t, "rfc", "reference") }
func TestSourceReviewedConfluenceMissingReview(t *testing.T) {
	t.Parallel()
	reviewedPublishCase(t, "rfc", "missing_review")
}
func TestSourceReviewedConfluenceUnchangedPayload(t *testing.T) {
	t.Parallel()
	reviewedPublishCase(t, "rfc", "unchanged")
}
