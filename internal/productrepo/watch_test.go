package productrepo

import (
	"context"
	"errors"
	"otto/internal/core"
	"testing"
)

func TestWatchReconcileCursorEffectsAndEventsCommitTogether(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	s, e := r.CreateStory(ctx, storyInput())
	if e != nil {
		t.Fatal(e)
	}
	open, e := r.CreateQuestion(ctx, NewQuestion{StoryID: s.ID, Text: "open", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	human, e := r.CreateQuestion(ctx, NewQuestion{StoryID: s.ID, Text: "human", CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	_, e = r.UpdateQuestion(ctx, human.ID, QuestionPatch{Status: ptr("answered"), Answer: ptr(ptr("human answer"))})
	if e != nil {
		t.Fatal(e)
	}
	e = r.CommitWatchReconcile(ctx, s.ID, nil, "cursor", []WatchAnswer{{ID: open.ID, Answer: "remote"}, {ID: human.ID, Answer: "overwrite"}}, []NewQuestion{{StoryID: s.ID, Text: "new", CreatedBy: "u"}}, []NewEvent{{StoryID: s.ID, Section: "watch", Kind: "reconciled", Summary: "updated"}})
	if e != nil {
		t.Fatal(e)
	}
	s, e = r.GetStory(ctx, s.ID)
	if e != nil || s.WatchCursor == nil || *s.WatchCursor != "cursor" {
		t.Fatal(s, e)
	}
	q, e := r.GetQuestion(ctx, open.ID)
	if e != nil || q.Status != "answered" || q.Answer == nil || *q.Answer != "remote" {
		t.Fatal(q, e)
	}
	q, e = r.GetQuestion(ctx, human.ID)
	if e != nil || q.Answer == nil || *q.Answer != "human answer" {
		t.Fatal(q, e)
	}
	qs, e := r.ListQuestions(ctx, s.ID)
	if e != nil || len(qs) != 3 {
		t.Fatal(qs, e)
	}
	ev, e := r.ListEvents(ctx, s.ID, nil)
	if e != nil || len(ev) != 1 || ev[0].Kind != "reconciled" {
		t.Fatal(ev, e)
	}
	e = r.CommitWatchReconcile(ctx, s.ID, nil, "stale", nil, nil, nil)
	var c core.Error
	if !errors.As(e, &c) || c.Kind != core.Conflict {
		t.Fatal(e)
	}
	e = r.CommitWatchReconcile(ctx, s.ID, ptr("cursor"), "invalid", nil, []NewQuestion{{StoryID: "foreign"}}, nil)
	if !errors.As(e, &c) || c.Kind != core.Invalid {
		t.Fatal(e)
	}
	s, e = r.GetStory(ctx, s.ID)
	if e != nil || s.WatchCursor == nil || *s.WatchCursor != "cursor" {
		t.Fatal(s, e)
	}
	e = r.CommitWatchReconcile(ctx, s.ID, ptr("cursor"), "invalid", []WatchAnswer{{ID: open.ID, Answer: "changed"}}, nil, []NewEvent{{StoryID: "foreign"}})
	if !errors.As(e, &c) || c.Kind != core.Invalid {
		t.Fatal(e)
	}
	q, e = r.GetQuestion(ctx, open.ID)
	if e != nil || q.Answer == nil || *q.Answer != "remote" {
		t.Fatal(q, e)
	}
}
func TestQuestionNoteEventSourceMutationsAndOrdering(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	q, e := r.CreateQuestion(ctx, NewQuestion{StoryID: "s", AnalysisID: ptr("a"), Text: "question", Rationale: "why", Category: "scope", CreatedBy: "u"})
	if e != nil || q.Status != "open" || q.Answer != nil || q.PostedRef != nil {
		t.Fatal(q, e)
	}
	v, e := r.UpdateQuestion(ctx, q.ID, QuestionPatch{Text: ptr("changed"), Answer: ptr(ptr("answer")), PostedRef: ptr(ptr("ref"))})
	if e != nil || v.Text != "changed" || v.Rationale != "why" || v.Answer == nil {
		t.Fatal(v, e)
	}
	var clear *string
	v, e = r.UpdateQuestion(ctx, q.ID, QuestionPatch{Answer: &clear, PostedRef: &clear})
	if e != nil || v.Answer != nil || v.PostedRef != nil {
		t.Fatal(v, e)
	}
	n, e := r.CreateNote(ctx, NewNote{StoryID: "s", Section: ptr("analysis"), Body: "body", AuthorID: "u"})
	if e != nil {
		t.Fatal(e)
	}
	n, e = r.UpdateNote(ctx, n.ID, "edited")
	if e != nil || n.Body != "edited" || n.Section == nil || *n.Section != "analysis" {
		t.Fatal(n, e)
	}
	notes, e := r.ListNotes(ctx, "s")
	if e != nil || len(notes) != 1 || notes[0].ID != n.ID {
		t.Fatal(notes, e)
	}
	for _, sec := range []string{"source", "watch"} {
		if _, e = r.AddEvent(ctx, NewEvent{StoryID: "s", Section: sec, Kind: "test", Summary: "sum", ActorID: ptr("u")}); e != nil {
			t.Fatal(e)
		}
	}
	ev, e := r.ListEvents(ctx, "s", ptr("watch"))
	if e != nil || len(ev) != 1 || ev[0].Section != "watch" {
		t.Fatal(ev, e)
	}
	if e = r.DeleteNote(ctx, n.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = r.GetNote(ctx, n.ID); e == nil {
		t.Fatal("note retained")
	}
	if e = r.DeleteQuestion(ctx, q.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = r.GetQuestion(ctx, q.ID); e == nil {
		t.Fatal("question retained")
	}
	if e = r.DeleteNote(ctx, "missing"); e != nil {
		t.Fatal(e)
	}
	if e = r.DeleteQuestion(ctx, "missing"); e != nil {
		t.Fatal(e)
	}
}
