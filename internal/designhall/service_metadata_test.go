package designhall

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"otto/internal/core"
	"otto/internal/events"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func rawPtr(s string) *json.RawMessage { v := json.RawMessage(s); return &v }
func waitPublicationQueued(t *testing.T, g *PublicationGuard) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		g.lock.mu.Lock()
		queued := len(g.lock.queue) > 0
		g.lock.mu.Unlock()
		if queued {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("actual publication waiter did not queue")
		}
		runtime.Gosched()
	}
}
func aliasedService(t *testing.T, s *Service) *Service {
	t.Helper()
	alias := filepath.Join(t.TempDir(), "data")
	if e := os.Symlink(s.DataDir(), alias); e != nil {
		t.Fatal(e)
	}
	return NewService(s.Store(), alias, nil)
}
func TestServiceMetadataAndApprovalShareCanonicalPublicationBoundary(t *testing.T) {
	s, _ := privateService(t)
	other := aliasedService(t, s)
	ctx := context.Background()
	a := createContent(t, s, "html", "Before", []byte("<p>body</p>")).Artifact
	actor := UserAuthor("u1")
	for _, approve := range []bool{false, true} {
		g, e := s.LockWorkingCopy(ctx, a.ID)
		if e != nil {
			t.Fatal(e)
		}
		done := make(chan error, 1)
		go func(approve bool) {
			if approve {
				_, e := other.Approve(ctx, a.ID, nil, actor)
				done <- e
			} else {
				_, e := other.UpdateMeta(ctx, a.ID, UpdateArtifactInput{Title: str("Acknowledged title")}, actor)
				done <- e
			}
		}(approve)
		waitPublicationQueued(t, g)
		select {
		case e := <-done:
			g.Release()
			t.Fatalf("bypassed canonical boundary: %v", e)
		default:
		}
		g.Release()
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
	saved := required(t, s.Store(), a.ID)
	eq(t, saved.Title, "Acknowledged title")
	eq(t, saved.Status, "approved")
	eq(t, saved.ApprovedVersionID, a.HeadVersionID)
}
func TestServiceAliasedMetadataPatchesPreserveAcknowledgedEdits(t *testing.T) {
	s, _ := privateService(t)
	other := aliasedService(t, s)
	ctx := context.Background()
	a := createContent(t, s, "html", "Before", []byte("<p>body</p>")).Artifact
	start := make(chan struct{})
	errs := make(chan error, 2)
	tags := []string{"acknowledged-tag"}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, e := s.UpdateMeta(ctx, a.ID, UpdateArtifactInput{Title: str("Acknowledged title"), Meta: rawPtr(`{"title_owner":true}`)}, UserAuthor("u1"))
		errs <- e
	}()
	go func() {
		defer wg.Done()
		<-start
		_, e := other.UpdateMeta(ctx, a.ID, UpdateArtifactInput{Tags: &tags, Meta: rawPtr(`{"tag_owner":true}`)}, UserAuthor("u1"))
		errs <- e
	}()
	close(start)
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	saved := required(t, s.Store(), a.ID)
	eq(t, saved.Title, "Acknowledged title")
	eq(t, saved.Tags, []string{"acknowledged-tag"})
	v := parsed(t, string(saved.Meta))
	if get(v, "title_owner") != true || get(v, "tag_owner") != true {
		t.Fatal(string(saved.Meta))
	}
}
func TestServiceThumbnailWaitsForAliasedMetadataPublication(t *testing.T) {
	s, _ := privateService(t)
	other := aliasedService(t, s)
	ctx := context.Background()
	a := createContent(t, s, "html", "Before", []byte("body")).Artifact
	g, e := s.LockWorkingCopy(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { _, e := other.SetThumbnail(ctx, a, []byte("\x89PNG\r\n\x1a\nnew-thumbnail")); done <- e }()
	waitPublicationQueued(t, g)
	select {
	case e := <-done:
		g.Release()
		t.Fatalf("thumbnail bypassed publication: %v", e)
	default:
	}
	g.Release()
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	saved := required(t, s.Store(), a.ID)
	if saved.ThumbBlob == nil {
		t.Fatal(saved)
	}
}
func TestServiceThumbnailStaleSnapshotRestoresAndGCs(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	a := createContent(t, s, "html", "Before", []byte("body")).Artifact
	thumbA, thumbB := []byte("\x89PNG\r\n\x1a\nthumbnail-a"), []byte("\x89PNG\r\n\x1a\nthumbnail-b")
	staleA, e := s.SetThumbnail(ctx, a, thumbA)
	if e != nil {
		t.Fatal(e)
	}
	currentB, e := s.SetThumbnail(ctx, staleA, thumbB)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.SetThumbnail(ctx, staleA, thumbA); e != nil {
		t.Fatal(e)
	}
	saved := required(t, s.Store(), a.ID)
	eq(t, saved.ThumbBlob, staleA.ThumbBlob)
	if !s.Blobs().Exists(ctx, *saved.ThumbBlob) || s.Blobs().Exists(ctx, *currentB.ThumbBlob) {
		t.Fatal("stale no-op or failed GC")
	}
}
func TestServiceUpdateMetaThumbnailReplacementGCsOldBlob(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	a := createContent(t, s, "html", "Thumbs", []byte("x")).Artifact
	old, e := s.SetThumbnail(ctx, a, []byte("\x89PNG\r\n\x1a\nold-thumb"))
	if e != nil {
		t.Fatal(e)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nnew-thumb"))
	updated, e := s.UpdateMeta(ctx, a.ID, UpdateArtifactInput{ThumbB64: &encoded}, UserAuthor("u1"))
	if e != nil {
		t.Fatal(e)
	}
	if updated.ThumbBlob == nil || *updated.ThumbBlob == *old.ThumbBlob || s.Blobs().Exists(ctx, *old.ThumbBlob) || !s.Blobs().Exists(ctx, *updated.ThumbBlob) {
		t.Fatal(updated)
	}
}
func TestServiceApproveNotifiesAndSignalsFlow(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	card := createContent(t, s, "scene3d", "Card", nil).Artifact
	site := createContent(t, s, "html", "Page", []byte(`<img src="otto://design/`+card.ID+`">`)).Artifact
	drainDesign(sub)
	approved, e := s.Approve(ctx, card.ID, nil, UserAuthor("u1"))
	if e != nil {
		t.Fatal(e)
	}
	eq(t, approved.Status, "approved")
	eq(t, approved.ApprovedVersionID, approved.HeadVersionID)
	notified, learning := false, false
	for _, event := range drainDesign(sub) {
		if l, ok := event.(events.DesignLinkUpdated); ok && l.ArtifactID == site.ID && l.Reason == "target_approved" {
			notified = true
		}
		if l, ok := event.(events.DesignLearningUpdate); ok && l.Kind == "status_change" {
			learning = true
		}
	}
	if !notified || !learning {
		t.Fatal(notified, learning)
	}
	agent := Author{Kind: "agent", ID: "u1", SessionID: str("sess1")}
	draft, e := s.CommitBytes(ctx, site, []byte("<h1>Agent</h1>"), saveOptions(nil, agent))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.CommitBytes(ctx, draft.Artifact, []byte("<h1>Human</h1>\n<p>x</p>"), saveOptions(nil, UserAuthor("u1"))); e != nil {
		t.Fatal(e)
	}
	sigs, e := s.Store().ListSignals(ctx, nil, &site.ID, str("edit_after_draft"), nil, 10)
	if e != nil || len(sigs) != 1 {
		t.Fatal(sigs, e)
	}
	payload := parsed(t, string(sigs[0].Payload))
	if get(payload, "agent_session_id") != "sess1" {
		t.Fatal(string(sigs[0].Payload))
	}
	n, ok := unsigned(get(get(payload, "summary"), "lines_added"))
	if !ok || n < 1 {
		t.Fatal(string(sigs[0].Payload))
	}
	if _, e = s.UpdateMeta(ctx, card.ID, UpdateArtifactInput{Status: str("shipped")}, UserAuthor("u1")); e != nil {
		t.Fatal(e)
	}
	shipped, e := s.Store().ListSignals(ctx, nil, &card.ID, str("shipped"), nil, 10)
	if e != nil || len(shipped) != 1 {
		t.Fatal(shipped, e)
	}
	if _, e = s.RecordSignal(ctx, card, SignalInput{ArtifactID: card.ID, Kind: "nope"}, UserAuthor("u1")); e == nil {
		t.Fatal("bad signal accepted")
	}
}
func TestServiceHardDeleteGCsPrivateBytesKeepsSharedAndSweepsOrphan(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	doomed := createContent(t, s, "html", "Doomed", []byte("<p>shared</p>"))
	secret, e := s.CommitBytes(ctx, doomed.Artifact, []byte("<p>secret</p>"), saveOptions(nil, UserAuthor("u1")))
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.SetThumbnail(ctx, secret.Artifact, []byte("\x89PNG\r\n\x1a\ndoomed-thumb"))
	if e != nil {
		t.Fatal(e)
	}
	keeper := createContent(t, s, "html", "Keeper", []byte("<p>shared</p>"))
	if !s.Blobs().Exists(ctx, secret.Version.BlobSHA256) {
		t.Fatal("missing secret")
	}
	if e = s.HardDelete(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	if s.Blobs().Exists(ctx, secret.Version.BlobSHA256) || s.Blobs().Exists(ctx, *a.ThumbBlob) || !s.Blobs().Exists(ctx, keeper.Version.BlobSHA256) {
		t.Fatal("GC mismatch")
	}
	orphan := mustPut(t, s.Blobs(), []byte("orphaned bytes"))
	removed, e := s.SweepOrphanBlobs(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, removed, []string{orphan})
	if s.Blobs().Exists(ctx, orphan) || !s.Blobs().Exists(ctx, keeper.Version.BlobSHA256) {
		t.Fatal("orphan sweep mismatch")
	}
}
func TestServiceMetadataValidationAndStatusTransitions(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	a := createContent(t, s, "html", "Before", []byte("body")).Artifact
	drainDesign(sub)
	for _, in := range []UpdateArtifactInput{{Title: str(" ")}, {ProjectID: str("missing")}, {Studio: str("GRAPHICS")}, {Status: str("unknown")}, {Status: str("approved")}, {Meta: rawPtr(`[]`)}, {ThumbB64: str("bad")}} {
		if _, e := s.UpdateMeta(ctx, a.ID, in, UserAuthor("u1")); e == nil {
			t.Fatal(in)
		}
	}
	saved := required(t, s.Store(), a.ID)
	eq(t, saved.Title, "Before")
	if len(drainDesign(sub)) != 0 {
		t.Fatal("invalid metadata emitted")
	}
	_, e := s.UpdateMeta(ctx, a.ID, UpdateArtifactInput{Status: str("archived")}, UserAuthor("u1"))
	if e != nil {
		t.Fatal(e)
	}
	archive := false
	for _, event := range drainDesign(sub) {
		if ev, ok := event.(events.DesignArtifactUpdated); ok && ev.Change == "archived" && ev.VersionID == nil && ev.Content == nil {
			archive = true
		}
	}
	if !archive {
		t.Fatal("missing archive event")
	}
	_, e = s.Approve(ctx, a.ID, str("wrong-version"), UserAuthor("u1"))
	errKind(t, e, core.NotFound)
	if got := required(t, s.Store(), a.ID); got.Status != "archived" {
		t.Fatal(got)
	}
	_ = strings.Contains
}
