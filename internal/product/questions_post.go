package product

import (
	"context"
	"fmt"
	"otto/internal/issues"
	"otto/internal/productrepo"
)

type PostedQuestion struct {
	ID        string
	Reference issues.CommentRef
}

// PostQuestions preserves the source request-owned action; unlike detached
// version/testcase publications it does not outlive caller cancellation.
func (s *Service) PostQuestions(ctx context.Context, storyID string, ids []string, _ *string, by string) ([]PostedQuestion, error) {
	empty := []PostedQuestion{}
	if len(ids) == 0 {
		return empty, nil
	}
	story, err := s.repo.GetStory(ctx, storyID)
	if err != nil {
		return nil, err
	}
	account, err := s.issues.GetAccount(ctx, story.AccountID)
	if err != nil {
		return nil, err
	}
	token, err := s.accountToken(account)
	if err != nil {
		return nil, err
	}
	selected := make([]productrepo.ProductQuestion, 0, len(ids))
	for _, id := range ids {
		q, e := s.repo.GetQuestion(ctx, id)
		if e != nil {
			return nil, e
		}
		if q.StoryID != storyID || q.Status == "answered" || q.Status == "discarded" {
			continue
		}
		selected = append(selected, q)
	}
	if len(selected) == 0 {
		return empty, nil
	}
	body := buildQuestionsComment(selected)
	var reference issues.CommentRef
	switch story.SourceKind {
	case "jira":
		reference, err = issues.NewTrackerForAccount(account, token).AddComment(ctx, story.SourceKey, body)
	case "confluence":
		var client *issues.ConfluenceClient
		client, err = issues.ConfluenceForAccount(account, token)
		if err == nil {
			var storage string
			storage, err = issues.MarkdownToStorage(body)
			if err == nil {
				reference, err = client.AddComment(ctx, story.SourceKey, storage)
			}
		}
	default:
		return nil, invalid("post_questions: unsupported source_kind: " + story.SourceKind)
	}
	if err != nil {
		return nil, err
	}
	posted := reference.ID
	if reference.URL != nil {
		posted = *reference.URL
	}
	results := make([]PostedQuestion, 0, len(selected))
	for _, q := range selected {
		status := "posted"
		ref := &posted
		if _, err = s.repo.UpdateQuestion(ctx, q.ID, productrepo.QuestionPatch{Status: &status, PostedRef: &ref}); err != nil {
			return nil, err
		}
		results = append(results, PostedQuestion{ID: q.ID, Reference: reference})
	}
	_, err = s.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: storyID, Section: "questions", Kind: "question_posted", Summary: fmt.Sprintf("Posted %d question(s) to %s %s", len(selected), story.SourceKind, story.SourceKey), ActorID: &by})
	if err != nil {
		return nil, err
	}
	return results, nil
}
