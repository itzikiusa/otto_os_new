package product

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/improve"
	"otto/internal/productrepo"
)

func (w *Watcher) pollStory(ctx context.Context, story productrepo.ProductStory) error {
	account, e := w.options.Product.issues.GetAccount(ctx, story.AccountID)
	var comments []CommentInfo
	if e == nil {
		if _, refreshError := w.options.Product.RefreshSource(ctx, story, account, story.CreatedBy); refreshError != nil && ctx.Err() == nil {
			slog.Warn("story watcher: refresh_source failed", "story", story.ID, "error", refreshError)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		comments, e = w.options.Product.ListNewComments(ctx, story, account, story.WatchCursor)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e != nil {
		w.notice("warn", fmt.Sprintf("Story %s: comments could not be synchronized", story.SourceKey), e.Error())
		return e
	}
	if len(comments) == 0 {
		return nil
	}
	next := AdvanceWatchCursor(story.WatchCursor, comments)
	if next == nil {
		return core.Error{Kind: core.Internal, Detail: "nonempty comment batch has no watch cursor"}
	}
	questions, e := w.options.Repository.ListQuestions(ctx, story.ID)
	if e != nil {
		return e
	}
	open := make([]productrepo.ProductQuestion, 0, len(questions))
	for _, q := range questions {
		if q.Status == "open" || q.Status == "posted" {
			open = append(open, q)
		}
	}
	texts := make([]string, 0, len(comments))
	for _, c := range comments {
		texts = append(texts, fmt.Sprintf("**%s** (%s): %s", c.Author, c.Created, c.BodyMD))
	}
	prompt, e := BuildReconcilePrompt(open, strings.Join(texts, "\n\n"))
	if e != nil {
		return e
	}
	prompt += "\n\n" + reconcileContract
	if ctx.Err() != nil {
		return ctx.Err()
	}
	w.pretrustUntrustedRoot()
	var output string
	for attempt := 0; attempt < 3; attempt++ {
		output, e = w.options.Orchestrator.RunAgentUntrusted(ctx, prompt, nil, watchReconcileTimeout)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e == nil {
			break
		}
		if attempt < 2 {
			slog.Warn("story watcher: reconciliation attempt failed", "story", story.ID, "attempt", attempt+1, "error", e)
			if delayError := w.clock.Sleep(ctx, time.Duration(2*(attempt+1))*time.Second); delayError != nil {
				return delayError
			}
		}
	}
	if e != nil {
		w.notice("warn", fmt.Sprintf("Story %s: reconciliation delayed", story.SourceKey), "New comments will be retried on the next poll.")
		return e
	}
	reconciled, e := parseReconcile(output)
	if e != nil {
		return e
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return w.commitReconciliation(ctx, story, comments, open, *next, reconciled)
}
func (w *Watcher) pretrustUntrustedRoot() {
	_, root := w.options.Orchestrator.UntrustedTrustTarget()
	if os.MkdirAll(root, 0777) == nil {
		if e := w.options.Trust.Ensure("claude", root); e != nil {
			slog.Warn("story watcher: pre-trust failed", "error", e)
		}
	}
}
func (w *Watcher) commitReconciliation(ctx context.Context, story productrepo.ProductStory, comments []CommentInfo, open []productrepo.ProductQuestion, next string, result reconcileResult) error {
	known := make(map[string]bool, len(open))
	for _, q := range open {
		known[q.ID] = true
	}
	answers := make([]productrepo.WatchAnswer, 0, len(result.Answered))
	for _, a := range result.Answered {
		if known[a.QuestionID] {
			answers = append(answers, productrepo.WatchAnswer{ID: a.QuestionID, Answer: a.Answer})
		}
	}
	questions := make([]productrepo.NewQuestion, 0, len(result.NewQuestions))
	for _, q := range result.NewQuestions {
		questions = append(questions, productrepo.NewQuestion{StoryID: story.ID, Text: q.Text, Rationale: q.Rationale, Category: q.Category, CreatedBy: story.CreatedBy})
	}
	recorded := make([]productrepo.NewEvent, 0, len(comments)+1)
	for _, c := range comments {
		body := []rune(c.BodyMD)
		if len(body) > 120 {
			body = body[:120]
		}
		recorded = append(recorded, productrepo.NewEvent{StoryID: story.ID, Section: "watch", Kind: "comment", Summary: c.Author + ": " + string(body)})
	}
	summary := result.RecommendedNextStep
	if summary == "" {
		summary = fmt.Sprintf("%d new comment(s) reconciled", len(comments))
	}
	recorded = append(recorded, productrepo.NewEvent{StoryID: story.ID, Section: "watch", Kind: "reconciled", Summary: summary})
	if e := w.options.Repository.CommitWatchReconcile(ctx, story.ID, story.WatchCursor, next, answers, questions, recorded); e != nil {
		return e
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	allQuestions, e := w.options.Repository.ListQuestions(ctx, story.ID)
	if e != nil {
		slog.Warn("story watcher: list_questions failed", "story", story.ID, "error", e)
		allQuestions = nil
	}
	notes, e := w.options.Repository.ListNotes(ctx, story.ID)
	if e != nil {
		slog.Warn("story watcher: list_notes failed", "story", story.ID, "error", e)
		notes = nil
	}
	narrative := BuildImproveNarrativeFromClarifications(story, allQuestions, notes)
	_, e = w.options.Improve.RunForNarrative(ctx, story.WorkspaceID, "story-comments", narrative, []string{"story-clarifying-questions", "po-story-overview"}, improve.TriggerScheduled)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e != nil {
		slog.Warn("story watcher: run_for_narrative failed", "story", story.ID, "error", e)
	}
	body := result.RecommendedNextStep
	if body == "" {
		body = fmt.Sprintf("%d new comment(s) processed", len(comments))
	}
	w.notice("info", fmt.Sprintf("Story %s: %d new comment(s)", story.SourceKey, len(comments)), body)
	return nil
}
func (w *Watcher) notice(level, title, body string) {
	_, _ = w.options.Events.Publish(events.Notice{Level: level, Title: title, Body: body})
}
