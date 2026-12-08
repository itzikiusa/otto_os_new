package product

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"otto/internal/core"
	"otto/internal/issues"
	"otto/internal/keyedlocks"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
	"otto/internal/serdejson"
	"strings"
)

type PublishAsStoryRequest struct {
	ReviewedAccountURL *string          `json:"reviewed_account_url"`
	ReviewedContent    *ReviewedContent `json:"reviewed_content"`
	AccountID          string           `json:"account_id"`
	ProjectKey         string           `json:"project_key"`
	IssueType          string           `json:"issue_type"`
}
type PublishAsRFCRequest struct {
	ReviewedAccountURL *string          `json:"reviewed_account_url"`
	ReviewedContent    *ReviewedContent `json:"reviewed_content"`
	AccountID          string           `json:"account_id"`
	SpaceKey           string           `json:"space_key"`
	ParentID           *string          `json:"parent_id"`
	Title              *string          `json:"title"`
}

var publicationLocks keyedlocks.Locks[string]
var reviewedContentSchema = serdejson.Schema{Name: "ReviewedContent", Fields: []serdejson.Field{
	{Name: "version_id", Kind: serdejson.String, Nullable: true}, stringField("body_sha256", false), stringField("title", false), stringField("source_kind", false), stringField("url", false),
}}

func publicationFields() []serdejson.Field {
	return []serdejson.Field{{Name: "reviewed_account_url", Kind: serdejson.String, Nullable: true, Default: true}, {Name: "reviewed_content", Kind: serdejson.Struct, Nullable: true, Default: true, Schema: &reviewedContentSchema}, stringField("account_id", false)}
}

var publishStorySchema = func() serdejson.Schema {
	f := publicationFields()
	f = append(f, stringField("project_key", false), stringField("issue_type", false))
	return serdejson.Schema{Name: "PublishAsStoryReq", Fields: f}
}()
var publishRFCSchema = func() serdejson.Schema {
	f := publicationFields()
	f = append(f, stringField("space_key", false), serdejson.Field{Name: "parent_id", Kind: serdejson.String, Nullable: true, Default: true}, serdejson.Field{Name: "title", Kind: serdejson.String, Nullable: true, Default: true})
	return serdejson.Schema{Name: "PublishAsRfcReq", Fields: f}
}()

func publicationRequestJSON(raw []byte, schema serdejson.Schema) ([]byte, error) {
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return nil, e
	}
	if v, ok := fields["reviewed_content"]; ok && strings.TrimSpace(string(v)) != "null" {
		normalized, e := materializeFindingsStruct(v, reviewedContentSchema)
		if e != nil {
			return nil, e
		}
		fields["reviewed_content"] = normalized
	}
	return json.Marshal(fields)
}
func (req *PublishAsStoryRequest) UnmarshalJSON(raw []byte) error {
	canonical, e := publicationRequestJSON(raw, publishStorySchema)
	if e != nil {
		return e
	}
	type alias PublishAsStoryRequest
	var v alias
	if e = json.Unmarshal(canonical, &v); e != nil {
		return e
	}
	*req = PublishAsStoryRequest(v)
	return nil
}
func (req *PublishAsRFCRequest) UnmarshalJSON(raw []byte) error {
	canonical, e := publicationRequestJSON(raw, publishRFCSchema)
	if e != nil {
		return e
	}
	type alias PublishAsRFCRequest
	var v alias
	if e = json.Unmarshal(canonical, &v); e != nil {
		return e
	}
	*req = PublishAsRFCRequest(v)
	return nil
}
func copyPublicationString(s *string) *string {
	if s == nil {
		return nil
	}
	v := *s
	return &v
}
func copyPublicationReview(v *ReviewedContent) *ReviewedContent {
	if v == nil {
		return nil
	}
	copy := *v
	copy.VersionID = copyPublicationString(v.VersionID)
	return &copy
}

// Close fences new publications and joins accepted commit work without canceling
// it between the remote create and its local binding. A timed wait retains this
// reachable owner; the host must retry it before closing repositories/secrets.
func (s *Service) Close(ctx context.Context) error {
	if s == nil || s.publications == nil {
		return nil
	}
	return s.publications.closeWithCancel(ctx, false)
}
func completePublication[T any](ctx context.Context, s *Service, what string, join bool, work func(context.Context) (T, error)) (T, error) {
	var zero T
	done, e := startStudio(s.publications, func(owned context.Context) (value T, err error) {
		defer func() {
			if p := recover(); p != nil {
				slog.Error("product publication task panicked", "operation", what)
				err = core.Error{Kind: core.Internal, Detail: fmt.Sprintf("%s: publish task failed: %v", what, p)}
			}
		}()
		return work(owned)
	})
	if e != nil {
		return zero, e
	}
	if join {
		result := <-done
		return result.value, result.err
	}
	select {
	case result := <-done:
		return result.value, result.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}
func (s *Service) PublishAsStory(ctx context.Context, id string, req PublishAsStoryRequest, by string) (ProductStoryDetail, error) {
	return s.publishAsStory(ctx, id, req, by, false)
}

// PublishAsStoryOwned joins this accepted irreversible commit even if the
// caller cancels. It returns the actual commit outcome, not an early ctx error.
func (s *Service) PublishAsStoryOwned(ctx context.Context, id string, req PublishAsStoryRequest, by string) (ProductStoryDetail, error) {
	return s.publishAsStory(ctx, id, req, by, true)
}
func (s *Service) publishAsStory(ctx context.Context, id string, req PublishAsStoryRequest, by string, join bool) (ProductStoryDetail, error) {
	req.ReviewedAccountURL = copyPublicationString(req.ReviewedAccountURL)
	req.ReviewedContent = copyPublicationReview(req.ReviewedContent)
	return completePublication(ctx, s, "publish_as_story", join, func(owned context.Context) (ProductStoryDetail, error) {
		guard, e := publicationLocks.Lock(owned, id)
		if e != nil {
			return ProductStoryDetail{}, e
		}
		defer guard.Close()
		return s.publishAsStoryLocked(owned, id, req, by)
	})
}
func (s *Service) PublishAsRFC(ctx context.Context, id string, req PublishAsRFCRequest, by string) (ProductStoryDetail, error) {
	return s.publishAsRFC(ctx, id, req, by, false)
}

// PublishAsRFCOwned is the joined borrower path, sharing the same transport,
// per-story lock and commit job as the disconnect-tolerant method above.
func (s *Service) PublishAsRFCOwned(ctx context.Context, id string, req PublishAsRFCRequest, by string) (ProductStoryDetail, error) {
	return s.publishAsRFC(ctx, id, req, by, true)
}
func (s *Service) publishAsRFC(ctx context.Context, id string, req PublishAsRFCRequest, by string, join bool) (ProductStoryDetail, error) {
	req.ReviewedAccountURL = copyPublicationString(req.ReviewedAccountURL)
	req.ReviewedContent = copyPublicationReview(req.ReviewedContent)
	req.ParentID = copyPublicationString(req.ParentID)
	req.Title = copyPublicationString(req.Title)
	return completePublication(ctx, s, "publish_as_rfc", join, func(owned context.Context) (ProductStoryDetail, error) {
		guard, e := publicationLocks.Lock(owned, id)
		if e != nil {
			return ProductStoryDetail{}, e
		}
		defer guard.Close()
		return s.publishAsRFCLocked(owned, id, req, by)
	})
}
func (s *Service) publishAccount(ctx context.Context, id string, reviewedURL *string) (issues.IssueAccount, string, error) {
	a, e := s.issues.GetAccount(ctx, id)
	if e != nil {
		return a, "", e
	}
	if reviewedURL != nil && *reviewedURL != a.BaseURL {
		return a, "", core.Error{Kind: core.Conflict, Detail: "The reviewed account destination changed. Create and review a new publication preview."}
	}
	token, e := s.accountToken(a)
	return a, token, e
}
func (s *Service) publishAsRFCLocked(ctx context.Context, id string, req PublishAsRFCRequest, by string) (ProductStoryDetail, error) {
	story, body, e := s.reviewedPublication(ctx, id, req.ReviewedContent)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	account, token, e := s.publishAccount(ctx, req.AccountID, req.ReviewedAccountURL)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	client, e := issues.ConfluenceForAccount(account, token)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	title := story.Title
	if req.Title != nil {
		title = *req.Title
	}
	storage, e := issues.MarkdownToStorage(body)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	page, e := client.CreatePage(ctx, req.SpaceKey, title, storage, req.ParentID)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	if _, e = s.repo.AddVersion(ctx, productrepo.NewVersion{StoryID: id, Kind: "published", Title: title, BodyMD: body, CreatedBy: by}); e != nil {
		return ProductStoryDetail{}, e
	}
	if _, e = s.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: id, Section: "publish", Kind: "published_rfc", Summary: "Published RFC to Confluence: " + page.URL, ActorID: &by}); e != nil {
		return ProductStoryDetail{}, e
	}
	if story.SourceKind == "draft" {
		kind, stage := "confluence", "refined"
		if _, e = s.repo.UpdateStory(ctx, id, productrepo.StoryPatch{SourceKind: &kind, AccountID: &req.AccountID, SourceKey: &page.ID, URL: &page.URL, Stage: &stage, Title: &title}); e != nil {
			return ProductStoryDetail{}, e
		}
	}
	return s.StoryDetail(ctx, id)
}
func publicationMeta(entries ...orderedjson.Entry) *string {
	v := orderedjson.New()
	for _, entry := range entries {
		v.Set(entry.Key, entry.Value)
	}
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		return nil
	}
	s := string(raw)
	return &s
}
func (s *Service) publishAsStoryLocked(ctx context.Context, id string, req PublishAsStoryRequest, by string) (ProductStoryDetail, error) {
	story, body, e := s.reviewedPublication(ctx, id, req.ReviewedContent)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	account, token, e := s.publishAccount(ctx, req.AccountID, req.ReviewedAccountURL)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	description := body
	if story.SourceKind == "confluence" && story.URL != "" {
		description = "> RFC: " + story.URL + "\n\n" + body
	}
	created, e := issues.NewTrackerForAccount(account, token).CreateIssue(ctx, req.ProjectKey, req.IssueType, story.Title, description)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	if story.SourceKind == "draft" {
		kind, stage := "jira", "refined"
		issueType := &req.IssueType
		if _, e = s.repo.UpdateStory(ctx, id, productrepo.StoryPatch{SourceKind: &kind, AccountID: &req.AccountID, SourceKey: &created.Key, URL: &created.URL, IssueType: &issueType, Stage: &stage}); e != nil {
			return ProductStoryDetail{}, e
		}
		if _, e = s.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: id, Section: "publish", Kind: "published_story", Summary: "Draft published as Jira issue: " + created.Key, ActorID: &by, MetaJSON: publicationMeta(orderedjson.Entry{Key: "key", Value: created.Key}, orderedjson.Entry{Key: "url", Value: created.URL})}); e != nil {
			return ProductStoryDetail{}, e
		}
		return s.StoryDetail(ctx, id)
	}
	next, e := s.repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: story.WorkspaceID, SourceKind: "jira", AccountID: req.AccountID, SourceKey: created.Key, Title: story.Title, URL: created.URL, IssueType: &req.IssueType, Stage: "imported", CWD: story.CWD, TreeKind: "story", CreatedBy: by})
	if e != nil {
		return ProductStoryDetail{}, e
	}
	if _, e = s.repo.AddVersion(ctx, productrepo.NewVersion{StoryID: next.ID, Kind: "source", Title: story.Title, BodyMD: body, CreatedBy: by}); e != nil {
		return ProductStoryDetail{}, e
	}
	if _, e = s.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: id, Section: "publish", Kind: "converted_to_story", Summary: "Converted to Jira story " + created.Key, ActorID: &by, MetaJSON: publicationMeta(orderedjson.Entry{Key: "new_story_id", Value: next.ID}, orderedjson.Entry{Key: "key", Value: created.Key})}); e != nil {
		return ProductStoryDetail{}, e
	}
	if _, e = s.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: next.ID, Section: "source", Kind: "imported_from_rfc", Summary: "Imported from RFC story " + id, ActorID: &by, MetaJSON: publicationMeta(orderedjson.Entry{Key: "source_story_id", Value: id})}); e != nil {
		return ProductStoryDetail{}, e
	}
	if story.SourceKind == "confluence" {
		if client, e := issues.ConfluenceForAccount(account, token); e == nil {
			if storage, e := issues.MarkdownToStorage("Linked Jira story: " + created.URL); e == nil {
				if _, e = client.AddComment(ctx, story.SourceKey, storage); e != nil {
					slog.Warn("product publication crosslink failed")
				}
			}
		}
	}
	return s.StoryDetail(ctx, next.ID)
}

// ParsePublishAsStoryRequest and ParsePublishAsRFCRequest reproduce the
// workflow's serde_json::from_value boundary. Raw DTO UnmarshalJSON above is
// deliberately distinct: it rejects duplicate fields but skips ignored values;
// Value first collapses duplicate keys and validates even unknown JSON values.
func ParsePublishAsStoryRequest(raw []byte) (PublishAsStoryRequest, error) {
	var out PublishAsStoryRequest
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return out, e
	}
	canonical, e := orderedjson.Marshal(v)
	if e != nil {
		return out, e
	}
	e = json.Unmarshal(canonical, &out)
	return out, e
}
func ParsePublishAsRFCRequest(raw []byte) (PublishAsRFCRequest, error) {
	var out PublishAsRFCRequest
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return out, e
	}
	canonical, e := orderedjson.Marshal(v)
	if e != nil {
		return out, e
	}
	e = json.Unmarshal(canonical, &out)
	return out, e
}
