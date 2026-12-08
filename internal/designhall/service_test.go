package designhall

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/core"
	"otto/internal/events"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func privateService(t *testing.T) (*Service, *events.Subscription) {
	t.Helper()
	_, store := privateStore(t)
	bus, e := events.NewBus(1024)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	sub := bus.Subscribe()
	t.Cleanup(sub.Close)
	return NewService(store, t.TempDir(), bus), sub
}
func contentInput(format, title string, b []byte) CreateInput {
	return CreateInput{WorkspaceID: "w1", Format: format, Title: title, Content: b, Meta: json.RawMessage(`{}`), CreatedBy: "u1", Author: UserAuthor("u1"), Validate: true}
}
func saveOptions(base *string, author Author) SaveOptions {
	return SaveOptions{Base: base, Kind: "autosave", Author: author, Provenance: json.RawMessage(`{}`), Validate: true, Change: "content"}
}
func createContent(t *testing.T, s *Service, format, title string, b []byte) SaveResult {
	t.Helper()
	r, e := s.CreateArtifact(context.Background(), contentInput(format, title, b))
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func drainDesign(sub *events.Subscription) []events.Event {
	out := []events.Event{}
	for {
		e, err := sub.TryRecv()
		if err != nil {
			return out
		}
		out = append(out, e)
	}
}
func TestServiceCreateSaveDedupConflictAndWorkingCopy(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	r := createContent(t, s, "html", "Landing", []byte("<h1>Hi</h1>"))
	if !r.Created || r.Version.Seq != 1 || r.Artifact.Studio != "frames" {
		t.Fatal(r)
	}
	p := s.WorkFile(r.Artifact)
	if p == nil {
		t.Fatal("missing work")
	}
	b, e := os.ReadFile(*p)
	if e != nil || string(b) != "<h1>Hi</h1>" {
		t.Fatal(string(b), e)
	}
	created := false
	for _, e := range drainDesign(sub) {
		if u, ok := e.(events.DesignArtifactUpdated); ok && u.Change == "created" && u.Content != nil && *u.Content == "<h1>Hi</h1>" {
			created = true
		}
	}
	if !created {
		t.Fatal("missing created event")
	}
	same, e := s.CommitBytes(ctx, r.Artifact, b, saveOptions(&r.Version.ID, UserAuthor("u1")))
	if e != nil || same.Created || same.Version.ID != r.Version.ID {
		t.Fatal(same, e)
	}
	v2, e := s.CommitBytes(ctx, r.Artifact, []byte("<h1>Hello</h1>"), saveOptions(&r.Version.ID, UserAuthor("u1")))
	if e != nil || v2.Version.Seq != 2 {
		t.Fatal(v2, e)
	}
	_, e = s.CommitBytes(ctx, v2.Artifact, []byte("<h1>Nope</h1>"), saveOptions(&r.Version.ID, UserAuthor("u1")))
	errKind(t, e, core.Conflict)
	h, b, e := s.HeadContent(ctx, v2.Artifact)
	if e != nil || h.ID != v2.Version.ID || string(b) != "<h1>Hello</h1>" {
		t.Fatal(h, string(b), e)
	}
	board := createContent(t, s, "excalidraw", "Board", nil)
	_, e = s.CommitBytes(ctx, board.Artifact, []byte("not json"), saveOptions(nil, UserAuthor("u1")))
	if e == nil {
		t.Fatal("invalid accepted")
	}
	v, e := s.ResolveVersion(ctx, v2.Artifact, "v1")
	if e != nil || v.Seq != 1 {
		t.Fatal(v, e)
	}
}
func TestServiceStaleSnapshotCannotDeduplicateNewHead(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	r := createContent(t, s, "html", "Draft", []byte("<p>one</p>"))
	v2, e := s.CommitBytes(ctx, r.Artifact, []byte("<p>two</p>"), saveOptions(nil, UserAuthor("u1")))
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.CommitBytes(ctx, r.Artifact, []byte("<p>one</p>"), saveOptions(&r.Version.ID, UserAuthor("u1")))
	errKind(t, e, core.Conflict)
	restore, e := s.CommitBytes(ctx, r.Artifact, []byte("<p>one</p>"), saveOptions(nil, UserAuthor("u1")))
	if e != nil || !restore.Created || restore.Version.Seq != v2.Version.Seq+1 {
		t.Fatal(restore, e)
	}
	p := s.WorkFile(restore.Artifact)
	b, e := os.ReadFile(*p)
	if e != nil || string(b) != "<p>one</p>" {
		t.Fatal(string(b), e)
	}
}
func TestServiceAliasesSerializeFullPublication(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	alias := filepath.Join(t.TempDir(), "data")
	if e := os.Symlink(s.DataDir(), alias); e != nil {
		t.Fatal(e)
	}
	other := NewService(s.Store(), alias, s.Bus())
	r := createContent(t, s, "html", "Concurrent", []byte("<p>initial</p>"))
	drainDesign(sub)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			service := s
			if i%2 == 1 {
				service = other
			}
			_, e := service.CommitBytes(ctx, r.Artifact, []byte(fmt.Sprintf("<p>writer %d</p>", i)), saveOptions(nil, UserAuthor("u1")))
			errs <- e
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	a := required(t, s.Store(), r.Artifact.ID)
	h, b, e := s.HeadContent(ctx, a)
	if e != nil || h.Seq != 9 {
		t.Fatal(h, e)
	}
	p := s.WorkFile(a)
	work, e := os.ReadFile(*p)
	if e != nil || string(work) != string(b) {
		t.Fatal(string(work), string(b), e)
	}
	last := int64(1)
	lastID, lastContent := "", ""
	for _, event := range drainDesign(sub) {
		if ev, ok := event.(events.DesignArtifactUpdated); ok && ev.Change == "content" && ev.VersionID != nil && ev.Content != nil {
			v, e := s.Store().GetVersion(ctx, *ev.VersionID)
			if e != nil || v == nil || v.Seq <= last {
				t.Fatalf("order %d %#v %v", last, v, e)
			}
			last = v.Seq
			lastID = *ev.VersionID
			lastContent = *ev.Content
		}
	}
	if lastID != h.ID || lastContent != string(b) {
		t.Fatal(lastID, h.ID, lastContent, string(b))
	}
	named, e := other.CommitNamed(ctx, r.Artifact, nil, nil, UserAuthor("u1"), "Named current", json.RawMessage(`{}`))
	if e != nil {
		t.Fatal(e)
	}
	got, e := s.VersionBytes(ctx, named.Version)
	if e != nil || string(got) != string(b) {
		t.Fatal(string(got), e)
	}
}
func TestServiceLinksBrokenCyclesAndExplicitGate(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	card := createContent(t, s, "scene3d", "Card", nil).Artifact
	doc := fmt.Sprintf(`{"type":"otto-site","pages":[{"id":"home","sections":[{"id":"hero","props":{"src":"otto://design/%s@approved"}},{"id":"faq","props":{"href":"otto://design/MISSING01"}},{"id":"bad","props":{"href":"otto://design/%s@v9"}}]}]}`, card.ID, card.ID)
	site := createContent(t, s, "otto-site", "Launch site", []byte(doc))
	if site.Links.Extracted != 3 {
		t.Fatal(site.Links)
	}
	reasons := map[string]bool{}
	for _, b := range site.Links.Broken {
		reasons[b.Reason] = true
	}
	if !reasons["missing_artifact"] || !reasons["missing_version"] {
		t.Fatal(reasons)
	}
	out, e := s.Store().LinksOut(ctx, site.Artifact.ID)
	if e != nil {
		t.Fatal(e)
	}
	broken, embed := 0, false
	for _, l := range out {
		if l.Broken {
			broken++
		}
		if l.Rel == "embeds" {
			embed = l.DstID == card.ID && l.Policy == "follow_approved" && l.SrcNode != nil && *l.SrcNode == "hero"
		}
	}
	if broken != 2 || !embed {
		t.Fatal(out)
	}
	extracted := false
	for _, e := range drainDesign(sub) {
		if l, ok := e.(events.DesignLinkUpdated); ok && l.Reason == "extracted" {
			extracted = true
		}
	}
	if !extracted {
		t.Fatal("no extracted event")
	}
	back := []byte(fmt.Sprintf(`{"type":"otto-scene3d","version":1,"objects":[],"meta":{"src":"otto://design/%s"}}`, site.Artifact.ID))
	saved, e := s.CommitBytes(ctx, card, back, saveOptions(nil, UserAuthor("u1")))
	if e != nil || len(saved.Links.Cycles) != 1 {
		t.Fatal(saved, e)
	}
	out, e = s.Store().LinksOut(ctx, card.ID)
	if e != nil || len(out) != 0 {
		t.Fatal(out, e)
	}
	_, e = s.CreateLink(ctx, card, CreateLinkInput{Rel: "embeds", DstKind: "artifact", DstID: site.Artifact.ID}, UserAuthor("u1"))
	errKind(t, e, core.Conflict)
}
func TestServiceRealSignalDiffAfterAgentDraft(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	input := contentInput("html", "Draft", []byte("a\nb\nc\n"))
	input.Author = Author{Kind: "agent", ID: "u1", SessionID: str("s1")}
	r, e := s.CreateArtifact(ctx, input)
	if e != nil {
		t.Fatal(e)
	}
	drainDesign(sub)
	saved, e := s.CommitBytes(ctx, r.Artifact, []byte("a\nc\nd\ne\n"), saveOptions(nil, UserAuthor("u1")))
	if e != nil {
		t.Fatal(e)
	}
	signals, e := s.Store().ListSignals(ctx, nil, &r.Artifact.ID, nil, nil, 10)
	if e != nil || len(signals) != 1 {
		t.Fatal(signals, e)
	}
	var payload map[string]json.RawMessage
	if e = json.Unmarshal(signals[0].Payload, &payload); e != nil {
		t.Fatal(e)
	}
	if signals[0].Kind != "edit_after_draft" || signals[0].VersionID == nil || *signals[0].VersionID != saved.Version.ID || string(payload["agent_session_id"]) != `"s1"` {
		t.Fatal(signals)
	}
	if !strings.Contains(string(payload["summary"]), `"lines_added":2`) || !strings.Contains(string(payload["summary"]), `"lines_removed":1`) {
		t.Fatal(string(payload["summary"]))
	}
	learning := false
	for _, e := range drainDesign(sub) {
		if _, ok := e.(events.DesignLearningUpdate); ok {
			learning = true
		}
	}
	if !learning {
		t.Fatal("no learning event")
	}
}
