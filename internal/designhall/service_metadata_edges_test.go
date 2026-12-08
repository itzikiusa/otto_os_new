package designhall

import (
	"context"
	"encoding/base64"
	"os"
	"otto/internal/core"
	"otto/internal/events"
	"strings"
	"testing"
)

func TestServiceThumbnailMimeNoopTimestampAndRepair(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	r := createContent(t, s, "html", "Thumb", []byte("x"))
	png := []byte("\x89PNG\r\n\x1a\nbody")
	drainDesign(sub)
	a, e := s.SetThumbnail(ctx, r.Artifact, png)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, a.UpdatedAt, r.Artifact.UpdatedAt)
	eq(t, a.HeadVersionID, r.Artifact.HeadVersionID)
	eq(t, len(drainDesign(sub)), 1)
	blob := s.Blobs().Root() + "/" + *a.ThumbBlob
	if e = os.WriteFile(blob, []byte("torn"), 0666); e != nil {
		t.Fatal(e)
	}
	same, e := s.SetThumbnail(ctx, r.Artifact, png)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, same.ThumbBlob, a.ThumbBlob)
	eq(t, same.UpdatedAt, a.UpdatedAt)
	eq(t, len(drainDesign(sub)), 0)
	got, e := s.Blobs().Get(ctx, *a.ThumbBlob)
	if e != nil || string(got) != string(png) {
		t.Fatal(string(got), e)
	}
	webp := []byte("RIFF1234WEBPpayload")
	if p := ThumbMIME(webp); p == nil || *p != "image/webp" {
		t.Fatal(p)
	}
	if _, e = s.SetThumbnail(ctx, a, webp); e != nil {
		t.Fatal(e)
	}
	encoded := base64.StdEncoding.EncodeToString(webp)
	_, e = s.UpdateMeta(ctx, a.ID, UpdateArtifactInput{ThumbB64: &encoded}, UserAuthor("u1"))
	errKind(t, e, core.Invalid)
	_, e = s.SetThumbnail(ctx, a, nil)
	errKind(t, e, core.Invalid)
	_, e = s.SetThumbnail(ctx, a, []byte("gif"))
	errKind(t, e, core.UnsupportedMedia)
	_, e = s.SetThumbnail(ctx, a, make([]byte, MaxThumbBytes+1))
	errKind(t, e, core.PayloadTooLarge)
}
func TestServiceMetadataFailedSQLReleasesReferenceAndDoesNotPublish(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	a := createContent(t, s, "html", "Before", []byte("x")).Artifact
	drainDesign(sub)
	execFixture(t, s.Store().Pool(), `CREATE TRIGGER reject_meta BEFORE UPDATE OF title ON design_artifacts BEGIN SELECT RAISE(ABORT,'private metadata failure');END`)
	png := []byte("\x89PNG\r\n\x1a\nnew")
	encoded := base64.StdEncoding.EncodeToString(png)
	_, e := s.UpdateMeta(ctx, a.ID, UpdateArtifactInput{Title: str("After"), ThumbB64: &encoded}, UserAuthor("u1"))
	errKind(t, e, core.Internal)
	saved := required(t, s.Store(), a.ID)
	eq(t, saved.Title, "Before")
	eq(t, saved.ThumbBlob, (*string)(nil))
	eq(t, len(drainDesign(sub)), 0)
	g, e := s.Blobs().GCGuard(ctx)
	if e != nil {
		t.Fatal(e)
	}
	g.Release()
	if !s.Blobs().Exists(ctx, SHA256Hex(png)) {
		t.Fatal("source leaves precommit orphan for later explicit sweep")
	}
}
func TestServiceThumbnailGCLeavesSharedVersionBlob(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	png := []byte("\x89PNG\r\n\x1a\nshared")
	keeper := createContent(t, s, "png", "Shared", png)
	a := createContent(t, s, "html", "Thumb", []byte("x")).Artifact
	a, e := s.SetThumbnail(ctx, a, png)
	if e != nil {
		t.Fatal(e)
	}
	a, e = s.SetThumbnail(ctx, a, []byte("\x89PNG\r\n\x1a\nother"))
	if e != nil {
		t.Fatal(e)
	}
	if !s.Blobs().Exists(ctx, keeper.Version.BlobSHA256) {
		t.Fatal("shared version blob collected")
	}
	eq(t, a.UpdatedAt, required(t, s.Store(), a.ID).UpdatedAt)
}
func TestServiceHardDeletePreservesCommittedFailureAndConsumerOrder(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	target := createContent(t, s, "html", "Target", []byte("private content"))
	consumer := createContent(t, s, "html", "Consumer", []byte(`<img src="otto://design/`+target.Artifact.ID+`">`))
	drainDesign(sub)
	blob := s.Blobs().Root() + "/" + target.Version.BlobSHA256
	if e := os.Rename(blob, blob+".fixture-backup"); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(blob, 0777); e != nil {
		t.Fatal(e)
	}
	work := *s.WorkFile(target.Artifact)
	if e := s.HardDelete(ctx, target.Artifact.ID); e != nil {
		t.Fatal(e)
	}
	a, e := s.Store().GetArtifact(ctx, target.Artifact.ID)
	if e != nil || a != nil {
		t.Fatal(a, e)
	}
	links, e := s.Store().LinksOut(ctx, consumer.Artifact.ID)
	if e != nil || len(links) != 1 || !links[0].Broken {
		t.Fatal(links, e)
	}
	seenConsumer, seenDeleted := false, false
	for _, event := range drainDesign(sub) {
		switch ev := event.(type) {
		case events.DesignLinkUpdated:
			if ev.ArtifactID == consumer.Artifact.ID && ev.Reason == "target_deleted" && ev.TargetVersionID == nil {
				seenConsumer = true
			}
		case events.DesignArtifactUpdated:
			if ev.ArtifactID == target.Artifact.ID && ev.Change == "deleted" {
				if !seenConsumer {
					t.Fatal("delete broadcast before consumer invalidation")
				}
				seenDeleted = true
			}
		}
	}
	if !seenDeleted {
		t.Fatal("no delete event")
	}
	if _, e := os.Stat(work); e != nil {
		t.Fatal("source leaves working mirror on hard delete", e)
	}
	if info, e := os.Stat(blob); e != nil || !info.IsDir() {
		t.Fatal("GC failure did not retain owned orphan", info, e)
	}
}
func TestServiceRecordSignalAttributionBoundsAndVersionAliasQuirk(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	a := createContent(t, s, "html", "Signal", []byte("x"))
	drainDesign(sub)
	actor := Author{Kind: "agent", ID: "real-actor", SessionID: str("original-session")}
	payload := rawPtr(`{"source_artifact_id":"source"}`)
	sig, e := s.RecordSignal(ctx, a.Artifact, SignalInput{ArtifactID: "ignored-other", Kind: "forked", ActorKind: str("system"), SessionID: str("request-session"), Payload: payload, VersionID: &a.Version.ID}, actor)
	if e != nil {
		t.Fatal(e)
	}
	if sig.ArtifactID != a.Artifact.ID || sig.ActorID != "real-actor" || sig.ActorKind != "system" || sig.SessionID == nil || *sig.SessionID != "request-session" {
		t.Fatal(sig)
	}
	_, e = s.RecordSignal(ctx, a.Artifact, SignalInput{Kind: "forked", Payload: rawPtr(`{}`)}, actor)
	errKind(t, e, core.Invalid)
	_, e = s.RecordSignal(ctx, a.Artifact, SignalInput{Kind: "review_comment", Payload: rawPtr(`{"x":"` + strings.Repeat("x", MaxSignalPayloadBytes) + `"}`)}, actor)
	errKind(t, e, core.PayloadTooLarge)
	_, e = s.RecordSignal(ctx, a.Artifact, SignalInput{Kind: "review_comment", ActorKind: str("ROOT")}, actor)
	errKind(t, e, core.Invalid)
	_, e = s.RecordSignal(ctx, a.Artifact, SignalInput{Kind: "review_comment", VersionID: str("v1")}, actor)
	errKind(t, e, core.Conflict)
	eq(t, len(drainDesign(sub)), 1)
}
func TestServiceDeleteLinkChecksOwnershipAndPreservesExtractedRows(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	target := createContent(t, s, "html", "Target", []byte("x"))
	src := createContent(t, s, "html", "Source", []byte(`<img src="otto://design/`+target.Artifact.ID+`">`))
	other := createContent(t, s, "html", "Other", []byte("other"))
	link, e := s.CreateLink(ctx, src.Artifact, CreateLinkInput{Rel: "references", DstKind: "artifact", DstID: target.Artifact.ID}, UserAuthor("u1"))
	if e != nil {
		t.Fatal(e)
	}
	drainDesign(sub)
	errKind(t, s.DeleteLink(ctx, other.Artifact, link.ID), core.NotFound)
	if e = s.DeleteLink(ctx, src.Artifact, link.ID); e != nil {
		t.Fatal(e)
	}
	out, e := s.Store().LinksOut(ctx, src.Artifact.ID)
	if e != nil || len(out) != 1 || out[0].Origin != "extracted" {
		t.Fatal(out, e)
	}
	errKind(t, s.DeleteLink(ctx, src.Artifact, out[0].ID), core.Conflict)
	eventsSeen := drainDesign(sub)
	if len(eventsSeen) != 1 {
		t.Fatal(eventsSeen)
	}
	ev, ok := eventsSeen[0].(events.DesignLinkUpdated)
	if !ok || ev.Reason != "deleted" || ev.TargetArtifactID == nil || *ev.TargetArtifactID != target.Artifact.ID || ev.TargetVersionID != nil {
		t.Fatal(eventsSeen)
	}
}
