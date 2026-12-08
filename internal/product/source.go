package product

import (
	"context"
	"encoding/json"
	"otto/internal/issues"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
	"strconv"
)

func rawPageVersion(raw *string) *int64 {
	if raw == nil {
		return nil
	}
	v, e := orderedjson.Decode([]byte(*raw))
	if e != nil {
		return nil
	}
	o, ok := v.(*orderedjson.Object)
	if !ok {
		return nil
	}
	value, ok := o.Get("version")
	if !ok {
		return nil
	}
	n, ok := value.(json.Number)
	if !ok {
		return nil
	}
	i, e := strconv.ParseInt(string(n), 10, 64)
	if e != nil {
		return nil
	}
	return &i
}
func (s *Service) accountToken(a issues.IssueAccount) (string, error) {
	token, ok, e := s.secrets.Get(a.TokenRef)
	if e != nil {
		return "", e
	}
	if !ok {
		return "", invalid("missing token for issue account " + a.ID)
	}
	return token, nil
}
func (s *Service) fetchSource(ctx context.Context, account issues.IssueAccount, kind, key string) (FetchedSource, error) {
	token, e := s.accountToken(account)
	if e != nil {
		return FetchedSource{}, e
	}
	switch kind {
	case "jira":
		issue, e := issues.NewTrackerForAccount(account, token).GetIssue(ctx, key)
		if e != nil {
			return FetchedSource{}, e
		}
		raw := orderedjson.New()
		raw.Set("key", issue.Key)
		raw.Set("summary", issue.Summary)
		raw.Set("status", issue.Status)
		raw.Set("issue_type", issue.IssueType)
		raw.Set("url", issue.URL)
		raw.Set("description", issue.Description)
		raw.Set("assignee", issue.Assignee)
		b, e := orderedjson.Marshal(raw)
		var rawJSON *string
		if e == nil {
			v := string(b)
			rawJSON = &v
		}
		var issueType *string
		if issue.IssueType != "" {
			issueType = &issue.IssueType
		}
		return FetchedSource{Title: issue.Summary, URL: issue.URL, BodyMD: issue.Description, RawJSON: rawJSON, IssueType: issueType}, nil
	case "confluence":
		client, e := issues.ConfluenceForAccount(account, token)
		if e != nil {
			return FetchedSource{}, e
		}
		page, e := client.GetPage(ctx, key)
		if e != nil {
			return FetchedSource{}, e
		}
		body := issues.StorageToMarkdown(page.BodyStorage)
		raw := orderedjson.New()
		raw.Set("id", page.ID)
		raw.Set("title", page.Title)
		raw.Set("body_storage", page.BodyStorage)
		raw.Set("version", page.Version)
		raw.Set("space_key", page.SpaceKey)
		raw.Set("url", page.URL)
		b, e := orderedjson.Marshal(raw)
		var rawJSON *string
		if e == nil {
			v := string(b)
			rawJSON = &v
		}
		issueType := "page"
		return FetchedSource{Title: page.Title, URL: page.URL, BodyMD: body, RawJSON: rawJSON, IssueType: &issueType}, nil
	default:
		return FetchedSource{}, invalid("unsupported source_kind: " + kind)
	}
}
func (s *Service) ImportStory(ctx context.Context, workspace string, req ImportStoryReq, user string) (ProductStoryDetail, error) {
	a, e := s.issues.GetAccount(ctx, req.AccountID)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	src, e := s.fetchSource(ctx, a, req.SourceKind, req.SourceKey)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	return s.recordImport(ctx, workspace, req, user, src)
}
func (s *Service) RefreshStory(ctx context.Context, id, user string) (ProductStoryDetail, error) {
	story, e := s.repo.GetStory(ctx, id)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	a, e := s.issues.GetAccount(ctx, story.AccountID)
	if e != nil {
		return ProductStoryDetail{}, e
	}
	if _, e = s.RefreshSource(ctx, story, a, user); e != nil {
		return ProductStoryDetail{}, e
	}
	return s.StoryDetail(ctx, id)
}
func (s *Service) RefreshSource(ctx context.Context, story productrepo.ProductStory, account issues.IssueAccount, user string) (bool, error) {
	src, e := s.fetchSource(ctx, account, story.SourceKind, story.SourceKey)
	if e != nil {
		return false, e
	}
	latest, e := s.repo.LatestSourceVersion(ctx, story.ID)
	if e != nil {
		return false, e
	}
	changed := latest == nil
	if latest != nil {
		a, b := rawPageVersion(latest.RawJSON), rawPageVersion(src.RawJSON)
		changed = latest.BodyMD != src.BodyMD || a == nil && b != nil || a != nil && b == nil || a != nil && b != nil && *a != *b
	}
	if changed {
		if _, e = s.repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "source", Title: src.Title, BodyMD: src.BodyMD, RawJSON: src.RawJSON, CreatedBy: user}); e != nil {
			return false, e
		}
		if _, e = s.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "source", Kind: "refreshed", Summary: "Refreshed " + story.SourceKind + " " + story.SourceKey, ActorID: &user}); e != nil {
			return false, e
		}
	}
	return changed, nil
}
