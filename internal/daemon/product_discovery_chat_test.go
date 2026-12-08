package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/canvas"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/providerresolve"
)

func TestProductDiscoveryChatActualOwnersLazyCRUDAndClosedTurnAudit(t *testing.T) {
	f, o := privateProductHost(t)
	owner, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close(context.Background())
	providers, e := providerresolve.New(f.store, o.Providers)
	if e != nil {
		t.Fatal(e)
	}
	data := filepath.Join(t.TempDir(), "uncreated")
	chat, e := product.NewDiscoveryChat(product.DiscoveryChatOptions{Runtime: owner.runtime, Providers: providers, Registry: o.Providers, Canvas: canvas.NewRepo(f.store), DataDir: data})
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: f.session.WorkspaceID, SourceKind: "draft", Title: "Discovery source", Stage: "draft", TreeKind: "story", CreatedBy: f.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	conversation, e := chat.CreateChat(ctx, f.owner, story.ID, product.CreateDiscoveryChatRequest{Title: ptrForProduct("  Specific discovery  ")})
	if e != nil || conversation.Title != "  Specific discovery  " || !strings.HasPrefix(conversation.CWD, data+"/product/discovery-chat/") {
		t.Fatal(conversation, e)
	}
	if _, e = os.Stat(data); !os.IsNotExist(e) {
		t.Fatal("create eagerly allocated source cwd", e)
	}
	rows, e := chat.ListChats(ctx, f.owner, story.ID)
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	detail, e := chat.GetChat(ctx, f.owner, conversation.ID)
	if e != nil || detail.Messages == nil || len(detail.Messages) != 0 {
		t.Fatal(detail, e)
	}
	archived, e := chat.ArchiveChat(ctx, f.owner, conversation.ID)
	if e != nil || archived.Status != "archived" {
		t.Fatal(archived, e)
	}
	if stopped, e := chat.StopTurn(ctx, f.owner, conversation.ID, "absent"); e != nil || stopped {
		t.Fatal(stopped, e)
	}
	if e = o.Turns.Close(ctx); e != nil {
		t.Fatal(e)
	}
	_, e = chat.SendMessage(ctx, f.owner, conversation.ID, product.SendDiscoveryChatRequest{Body: "Keep user context before failed real turn", TurnID: ptrForProduct("closed-real-turn")})
	if e == nil {
		t.Fatal("closed actual Turns accepted")
	}
	detail, e = chat.GetChat(ctx, f.owner, conversation.ID)
	if e != nil || len(detail.Messages) != 1 || detail.Messages[0].Body != "Keep user context before failed real turn" || detail.Messages[0].MetaJSON == nil || !strings.Contains(*detail.Messages[0].MetaJSON, "Discovery source") {
		t.Fatal(detail, e)
	}
	if _, e = os.Stat(data); !os.IsNotExist(e) {
		t.Fatal("source discovery send should not add unsourced cwd creation", e)
	}
	if o.Manager.LiveCount() != 0 {
		t.Fatal("closed turn created process")
	}
	if e = owner.runtime.Close(ctx); e != nil {
		t.Fatal(e)
	}
	_, e = chat.SendMessage(ctx, f.owner, conversation.ID, product.SendDiscoveryChatRequest{Body: "closing admission"})
	if e == nil || !strings.Contains(e.Error(), "closing") {
		t.Fatal(e)
	}
	after, e := chat.GetChat(ctx, f.owner, conversation.ID)
	if e != nil || len(after.Messages) != 1 {
		t.Fatal(after, e)
	}
}

func TestProductDiscoveryChatExplicitApplyUsesActualSelectedRepositories(t *testing.T) {
	f, o := privateProductHost(t)
	owner, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close(context.Background())
	providers, e := providerresolve.New(f.store, o.Providers)
	if e != nil {
		t.Fatal(e)
	}
	scenes := canvas.NewRepo(f.store)
	chat, e := product.NewDiscoveryChat(product.DiscoveryChatOptions{Runtime: owner.runtime, Providers: providers, Registry: o.Providers, Canvas: scenes, DataDir: filepath.Join(t.TempDir(), "uncreated")})
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: f.session.WorkspaceID, SourceKind: "draft", Title: "Keep original title", Stage: "draft", TreeKind: "story", CreatedBy: f.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	conversation, e := chat.CreateChat(ctx, f.owner, story.ID, product.CreateDiscoveryChatRequest{})
	if e != nil {
		t.Fatal(e)
	}
	apply := func(raw string) product.DiscoveryApplyResult {
		t.Helper()
		out, e := chat.ApplyAction(ctx, f.owner, conversation.ID, []byte(raw))
		if e != nil {
			t.Fatal(e)
		}
		if out.CreatedQuestionIDs == nil || out.CreatedNoteIDs == nil {
			t.Fatal("source empty arrays lost", out)
		}
		return out
	}
	if out := apply(`{"type":"apply_draft","title":"  ","body_md":"Actual explicitly approved draft"}`); !out.StoryUpdated {
		t.Fatal(out)
	}
	after, e := o.Repository.GetStory(ctx, story.ID)
	if e != nil || after.Title != "Keep original title" {
		t.Fatal(after, e)
	}
	v, e := o.Repository.LatestVersionOfKind(ctx, story.ID, "draft")
	if e != nil || v == nil || v.BodyMD != "Actual explicitly approved draft" {
		t.Fatal(v, e)
	}
	out := apply(`{"type":"add_questions","questions":[{"text":"  "},{"text":" raw question ","category":""},{"text":"second"}]}`)
	if len(out.CreatedQuestionIDs) != 2 {
		t.Fatal(out)
	}
	q, e := o.Repository.GetQuestion(ctx, out.CreatedQuestionIDs[0])
	if e != nil || q.Text != " raw question " || q.Category != "" || q.Rationale != "" {
		t.Fatal(q, e)
	}
	q, e = o.Repository.GetQuestion(ctx, out.CreatedQuestionIDs[1])
	if e != nil || q.Category != "other" {
		t.Fatal(q, e)
	}
	out = apply(`{"type":"add_notes","notes":[{"body":"\t"},{"body":" raw note "}]}`)
	if len(out.CreatedNoteIDs) != 1 {
		t.Fatal(out)
	}
	notes, e := o.Repository.ListNotes(ctx, story.ID)
	if e != nil || len(notes) != 1 || notes[0].Section == nil || *notes[0].Section != "discovery" || notes[0].Body != " raw note " {
		t.Fatal(notes, e)
	}
	out = apply(`{"type":"create_canvas","nodes":[{"id":"a","label":"Start"}],"edges":[]}`)
	if out.CanvasID == nil {
		t.Fatal(out)
	}
	scene, e := scenes.Get(ctx, *out.CanvasID)
	if e != nil || scene == nil || scene.StoryID == nil || *scene.StoryID != story.ID || scene.WorkspaceID != story.WorkspaceID || scene.Title != "Discovery diagram" || scene.Provider != "claude" || !strings.Contains(scene.DocJSON, "flowchart TD") {
		t.Fatal(scene, e)
	}
	if _, e = chat.ApplyAction(ctx, f.owner, conversation.ID, []byte(`{"type":"unknown"}`)); e == nil || !strings.Contains(e.Error(), "unknown discovery action type: unknown") {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec(`CREATE TRIGGER private_discovery_question_fail BEFORE INSERT ON product_questions WHEN NEW.text='fail' BEGIN SELECT RAISE(ABORT,'owned question failure'); END`); e != nil {
		t.Fatal(e)
	}
	if _, e = chat.ApplyAction(ctx, f.owner, conversation.ID, []byte(`{"type":"add_questions","questions":[{"text":"committed before later failure"},{"text":"fail"}]}`)); e == nil {
		t.Fatal("later source sequential write failure swallowed")
	}
	questions, e := o.Repository.ListQuestions(ctx, story.ID)
	if e != nil || len(questions) != 3 {
		t.Fatal("earlier source write rolled back", questions, e)
	}
}
