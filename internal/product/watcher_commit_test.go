package product

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"otto/internal/productrepo"
)

func TestWatcherReconcileCommitsCapturedQuestionSetCursorEventsBeforeBestEffortImprove(t *testing.T) {
	w, o := privateWatcherFixture(t)
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "jira", SourceKey: "PROJ-5", Title: "Commit source", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	question := func(text string) productrepo.ProductQuestion {
		q, e := o.Repository.CreateQuestion(ctx, productrepo.NewQuestion{StoryID: story.ID, Text: text, Rationale: "why", Category: "scope", CreatedBy: "owner"})
		if e != nil {
			t.Fatal(e)
		}
		return q
	}
	first, human := question("First?"), question("Human answered meanwhile?")
	captured := []productrepo.ProductQuestion{first, human}
	late := question("Created after open-question snapshot?")
	humanAnswer := ptr("human wins")
	if _, e = o.Repository.UpdateQuestion(ctx, human.ID, productrepo.QuestionPatch{Status: ptr("answered"), Answer: &humanAnswer}); e != nil {
		t.Fatal(e)
	}
	comments := []CommentInfo{{ID: "comment-1", Author: "PO", Created: "2026-10-24T12:00:00Z", BodyMD: strings.Repeat("🙂", 121)}}
	next := AdvanceWatchCursor(nil, comments)
	result := reconcileResult{Answered: []reconcileAnswer{{first.ID, " source answer "}, {human.ID, "overwrite human"}, {late.ID, "invented late answer"}}, NewQuestions: []reconcileQuestion{{" new question ", " source rationale ", " custom "}}, RecommendedNextStep: " next step "}
	sub := o.Events.Subscribe()
	defer sub.Close()
	if e = w.commitReconciliation(ctx, story, comments, captured, *next, result); e != nil {
		t.Fatal(e)
	}
	saved, e := o.Repository.GetStory(ctx, story.ID)
	if e != nil || saved.WatchCursor == nil || *saved.WatchCursor != *next {
		t.Fatal(saved, e)
	}
	q, e := o.Repository.GetQuestion(ctx, first.ID)
	if e != nil || q.Status != "answered" || q.Answer == nil || *q.Answer != " source answer " {
		t.Fatal(q, e)
	}
	q, e = o.Repository.GetQuestion(ctx, human.ID)
	if e != nil || q.Answer == nil || *q.Answer != "human wins" {
		t.Fatal(q, e)
	}
	q, e = o.Repository.GetQuestion(ctx, late.ID)
	if e != nil || q.Status != "open" || q.Answer != nil {
		t.Fatal(q, e)
	}
	questions, e := o.Repository.ListQuestions(ctx, story.ID)
	if e != nil || len(questions) != 4 {
		t.Fatal(questions, e)
	}
	found := false
	for _, q := range questions {
		if q.Text == " new question " {
			found = q.Rationale == " source rationale " && q.Category == " custom " && q.CreatedBy == "owner"
		}
	}
	if !found {
		t.Fatal(questions)
	}
	rows, e := o.Repository.ListEvents(ctx, story.ID, ptr("watch"))
	if e != nil || len(rows) != 2 || rows[0].Kind != "comment" || rows[1].Kind != "reconciled" || rows[1].Summary != " next step " {
		t.Fatal(rows, e)
	}
	if !utf8.ValidString(rows[0].Summary) || len([]rune(strings.TrimPrefix(rows[0].Summary, "PO: "))) != 120 || rows[0].ActorID != nil || rows[0].MetaJSON != nil {
		t.Fatal(rows[0])
	}
	notice := nextWatcherNotice(t, sub)
	if notice.Level != "info" || notice.Title != "Story PROJ-5: 1 new comment(s)" || notice.Body != " next step " {
		t.Fatal(notice)
	}
}
func TestWatcherReconcileFailedTransactionDoesNotAcknowledgeOrPublish(t *testing.T) {
	for _, failure := range []string{"event-write", "cursor-stale"} {
		t.Run(failure, func(t *testing.T) {
			w, o := privateWatcherFixture(t)
			ctx := context.Background()
			story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "jira", SourceKey: "PROJ-5", Title: "Atomic source", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
			if e != nil {
				t.Fatal(e)
			}
			q, e := o.Repository.CreateQuestion(ctx, productrepo.NewQuestion{StoryID: story.ID, Text: "Question", Rationale: "why", Category: "scope", CreatedBy: "owner"})
			if e != nil {
				t.Fatal(e)
			}
			if failure == "event-write" {
				_, e = o.Store.Writer.Exec(`CREATE TRIGGER fail_watch_event BEFORE INSERT ON product_events WHEN NEW.section='watch' BEGIN SELECT RAISE(ABORT,'owned watch event failure');END`)
			} else {
				_, e = o.Store.Writer.Exec(`UPDATE product_stories SET watch_cursor='newer-owner' WHERE id=?`, story.ID)
			}
			if e != nil {
				t.Fatal(e)
			}
			sub := o.Events.Subscribe()
			defer sub.Close()
			e = w.commitReconciliation(ctx, story, []CommentInfo{{ID: "new", Author: "PO", Created: "2026-10-24T12:00:00Z", BodyMD: "answer"}}, []productrepo.ProductQuestion{q}, "2026-10-24T12:00:00Z|new", reconcileResult{Answered: []reconcileAnswer{{q.ID, "answer"}}, NewQuestions: []reconcileQuestion{{"new question", "why", "scope"}}})
			if e == nil {
				t.Fatal("failed transaction reported success")
			}
			saved, e := o.Repository.GetStory(ctx, story.ID)
			if e != nil {
				t.Fatal(e)
			}
			if failure == "event-write" && saved.WatchCursor != nil {
				t.Fatal(saved)
			}
			if failure == "cursor-stale" && (saved.WatchCursor == nil || *saved.WatchCursor != "newer-owner") {
				t.Fatal(saved)
			}
			after, e := o.Repository.GetQuestion(ctx, q.ID)
			if e != nil || after.Status != "open" || after.Answer != nil {
				t.Fatal(after, e)
			}
			questions, e := o.Repository.ListQuestions(ctx, story.ID)
			if e != nil || len(questions) != 1 {
				t.Fatal(questions, e)
			}
			events, e := o.Repository.ListEvents(ctx, story.ID, ptr("watch"))
			if e != nil || len(events) != 0 {
				t.Fatal(events, e)
			}
			if v, e := sub.TryRecv(); e == nil {
				t.Fatal("failed transaction published completion", v)
			}
		})
	}
}
