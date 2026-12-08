package product

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/productrepo"
)

func TestDiscoveryContextActualFilesVersionPriorityAndConfinedStrictText(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	root := t.TempDir()
	d := &DiscoveryChat{options: DiscoveryChatOptions{Runtime: r, DataDir: root}}
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "title fallback", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range []struct{ kind, body string }{{"source", "source body"}, {"draft", "draft selected"}, {"suggested", "\t "}} {
		if _, e = o.Repository.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: v.kind, Title: "version", BodyMD: v.body, CreatedBy: "owner"}); e != nil {
			t.Fatal(e)
		}
	}
	attachment := func(filename, mime, path string) {
		t.Helper()
		_, e := o.Repository.CreateAttachment(ctx, productrepo.NewAttachment{StoryID: story.ID, WorkspaceID: story.WorkspaceID, Filename: filename, Mime: mime, StoragePath: path, Kind: "mockup", Source: "upload", CreatedBy: "owner"})
		if e != nil {
			t.Fatal(e)
		}
	}
	if e = os.WriteFile(filepath.Join(root, "good.mmd"), []byte("inline unique "+strings.Repeat("🙂", 4100)), 0600); e != nil {
		t.Fatal(e)
	}
	attachment("flow.MMD", "application/octet-stream", "good.mmd")
	if e = os.WriteFile(filepath.Join(root, "invalid.md"), []byte{'x', 0xff, 'y'}, 0600); e != nil {
		t.Fatal(e)
	}
	attachment("invalid.md", "text/markdown", "invalid.md")
	outside := filepath.Join(t.TempDir(), "outside.md")
	if e = os.WriteFile(outside, []byte("secret sentinel must not be included"), 0600); e != nil {
		t.Fatal(e)
	}
	attachment("absolute-danger.md", "text/plain", outside)
	attachment("traversing-danger.md", "text/plain", "../outside.md")
	for _, q := range []struct{ text, status string }{{"open included", "open"}, {"posted excluded", "posted"}, {"answered excluded", "answered"}} {
		row, e := o.Repository.CreateQuestion(ctx, productrepo.NewQuestion{StoryID: story.ID, Text: q.text, Rationale: "why", Category: "scope", CreatedBy: "owner"})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = o.Repository.UpdateQuestion(ctx, row.ID, productrepo.QuestionPatch{Status: &q.status}); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = o.Repository.CreateNote(ctx, productrepo.NewNote{StoryID: story.ID, Body: "actual stored note", AuthorID: "owner"}); e != nil {
		t.Fatal(e)
	}
	text := d.assembleContext(ctx, story.ID)
	for _, want := range []string{"draft selected", "inline unique", "flow.MMD", "[truncated]", "invalid.md", "open included", "actual stored note"} {
		if !strings.Contains(text, want) {
			t.Fatal("missing", want, text)
		}
	}
	for _, forbidden := range []string{"source body", "secret sentinel", "absolute-danger", "traversing-danger", "posted excluded", "answered excluded", "x�y"} {
		if strings.Contains(text, forbidden) {
			t.Fatal("source context overread", forbidden, text)
		}
	}
	if strings.Count(text, "🙂") != 4000-len("inline unique ") {
		t.Fatal("attachment scalar cap", strings.Count(text, "🙂"))
	}
}

func TestDiscoveryActionsRetainSourceValueOrderBitsAndRemoveOnlyMatchingSpan(t *testing.T) {
	raw := "Example {\"n\":1} before. ```json\n{\"actions\":[{\"type\":\"add_notes\",\"n\":1000000000000000.1,\"z\":1,\"z\":2,\"notes\":[]}]}\n``` After."
	markdown, actions := splitDiscoveryActions(raw)
	if markdown != "Example {\"n\":1} before.\n\nAfter." || actions == nil {
		t.Fatal(markdown, actions)
	}
	if !strings.Contains(*actions, `"n":1000000000000000.0,"z":2,"notes":[]`) {
		t.Fatal("source number projection/order/duplicate position", *actions)
	}
	if markdown, actions = splitDiscoveryActions("```json\n{\"actions\":[]}\n```"); actions != nil || !strings.Contains(markdown, "actions") {
		t.Fatal(markdown, actions)
	}
	if markdown, actions = splitDiscoveryActions("```json\n{\"actions\":[1],\"bad\":1e999}\n``` trailing"); actions != nil || !strings.Contains(markdown, "trailing") {
		t.Fatal(markdown, actions)
	}
}
