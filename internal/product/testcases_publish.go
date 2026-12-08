package product

import (
	"context"
	"log/slog"
	"otto/internal/issues"
	"otto/internal/productrepo"
)

func (s *Service) PublishTestcases(ctx context.Context, id, by string, spaceKey, parentID *string) (string, error) {
	spaceKey, parentID = copyPublicationString(spaceKey), copyPublicationString(parentID)
	return completePublication(ctx, s, "publish_testcases", false, func(owned context.Context) (string, error) {
		run, e := s.repo.GetTestcaseRun(owned, id)
		if e != nil {
			return "", e
		}
		guard, e := publicationLocks.Lock(owned, run.StoryID)
		if e != nil {
			return "", e
		}
		defer guard.Close()
		// Re-read run/story page bindings after the preceding publication commits.
		return s.publishTestcasesLocked(owned, id, by, spaceKey, parentID)
	})
}
func (s *Service) publishTestcasesLocked(ctx context.Context, id, by string, spaceKey, parentID *string) (string, error) {
	run, err := s.repo.GetTestcaseRun(ctx, id)
	if err != nil {
		return "", err
	}
	story, err := s.repo.GetStory(ctx, run.StoryID)
	if err != nil {
		return "", err
	}
	account, err := s.issues.GetAccount(ctx, story.AccountID)
	if err != nil {
		return "", err
	}
	token, err := s.accountToken(account)
	if err != nil {
		return "", err
	}
	cases, err := s.repo.ListTestcases(ctx, id)
	if err != nil {
		return "", err
	}
	approved := []productrepo.ProductTestcase{}
	for _, item := range cases {
		if item.Status == "approved" {
			approved = append(approved, item)
		}
	}
	if len(approved) == 0 {
		return "", invalid("no approved test cases to publish")
	}
	storage, err := issues.MarkdownToStorage(RenderTestcasesMarkdown(story.Title, approved))
	if err != nil {
		return "", err
	}
	title := "Test Cases — " + story.Title
	space := ""
	if spaceKey != nil {
		space = *spaceKey
	} else if story.SourceKind == "confluence" {
		client, e := issues.ConfluenceForAccount(account, token)
		if e != nil {
			return "", e
		}
		page, e := client.GetPage(ctx, story.SourceKey)
		if e != nil {
			return "", e
		}
		space = page.SpaceKey
	} else {
		return "", invalid("space_key required to publish a Jira story's test cases")
	}
	client, err := issues.ConfluenceForAccount(account, token)
	if err != nil {
		return "", err
	}
	var cached *issues.ConfluencePage
	if run.ConfluencePageID == nil && story.ConfluenceTestsPageID != nil {
		if p, e := client.GetPage(ctx, *story.ConfluenceTestsPageID); e == nil {
			cached = &p
		}
	}
	var page issues.ConfluencePage
	switch {
	case run.ConfluencePageID != nil:
		existing, e := client.GetPage(ctx, *run.ConfluencePageID)
		if e != nil {
			return "", e
		}
		page, err = client.UpdatePage(ctx, *run.ConfluencePageID, title, storage, existing.Version)
	case cached != nil:
		page, err = client.UpdatePage(ctx, cached.ID, title, storage, cached.Version)
	default:
		page, err = client.CreatePage(ctx, space, title, storage, parentID)
	}
	if err != nil {
		return "", err
	}
	status := "published"
	if _, err = s.repo.SetTestcaseRun(ctx, id, &status, &page.ID, &page.URL); err != nil {
		return "", err
	}
	if story.SourceKind == "jira" {
		if _, e := issues.NewTrackerForAccount(account, token).AddComment(ctx, story.SourceKey, "Otto test cases published: "+page.URL); e != nil {
			slog.Warn("publish_testcases: failed to add Jira comment", "story", story.SourceKey, "error", e)
		}
	}
	pageID, pageURL := &page.ID, &page.URL
	if _, err = s.repo.UpdateStory(ctx, story.ID, productrepo.StoryPatch{ConfluenceTestsPageID: &pageID, ConfluenceTestsURL: &pageURL}); err != nil {
		return "", err
	}
	if _, err = s.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "publish", Kind: "tests_published", Summary: "Test cases published to Confluence: " + page.URL, ActorID: &by}); err != nil {
		return "", err
	}
	return page.URL, nil
}
