package designhall

import (
	"context"
	"fmt"
	"os"
	"otto/internal/core"
	"otto/internal/events"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestServiceCommittedTruthSurvivesMirrorAndReindexFailure(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	r := createContent(t, s, "html", "Truth", []byte("old"))
	drainDesign(sub)
	path := *s.WorkFile(r.Artifact)
	if e := os.Remove(path); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(path, 0777); e != nil {
		t.Fatal(e)
	}
	execFixture(t, s.Store().Pool(), `CREATE TRIGGER reject_extracted BEFORE INSERT ON design_links BEGIN SELECT RAISE(ABORT,'private reindex refusal');END`)
	body := []byte(`<img src="otto://design/missing">truth`)
	saved, e := s.CommitBytes(ctx, r.Artifact, body, saveOptions(&r.Version.ID, UserAuthor("u1")))
	if e != nil || !saved.Created || saved.Version.Seq != 2 || saved.Links.Extracted != 0 {
		t.Fatal(saved, e)
	}
	_, actual, e := s.HeadContent(ctx, saved.Artifact)
	if e != nil || string(actual) != string(body) {
		t.Fatal(string(actual), e)
	}
	info, e := os.Stat(path)
	if e != nil || !info.IsDir() {
		t.Fatal(info, e)
	}
	files, e := os.ReadDir(filepath.Dir(path))
	if e != nil {
		t.Fatal(e)
	}
	for _, f := range files {
		if strings.HasPrefix(f.Name(), ".otto-save-") {
			t.Fatal("temp leak")
		}
	}
	updates := 0
	for _, event := range drainDesign(sub) {
		if u, ok := event.(events.DesignArtifactUpdated); ok {
			if u.VersionID == nil || *u.VersionID != saved.Version.ID || u.Content == nil || *u.Content != string(body) {
				t.Fatal(u)
			}
			updates++
		}
		if _, ok := event.(events.DesignLinkUpdated); ok {
			t.Fatal("failed reindex broadcast")
		}
	}
	if updates != 1 {
		t.Fatal(updates)
	}
}
func TestServiceNoopDoesNotRepairMirrorOrEmitAndForceDoes(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	r := createContent(t, s, "html", "Noop", []byte("same"))
	drainDesign(sub)
	p := *s.WorkFile(r.Artifact)
	if e := os.Remove(p); e != nil {
		t.Fatal(e)
	}
	same, e := s.CommitBytes(ctx, r.Artifact, []byte("same"), saveOptions(nil, UserAuthor("u1")))
	if e != nil || same.Created {
		t.Fatal(same, e)
	}
	if _, e = os.Stat(p); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if len(drainDesign(sub)) != 0 {
		t.Fatal("noop emitted")
	}
	o := saveOptions(&r.Version.ID, UserAuthor("u1"))
	o.Force = true
	forced, e := s.CommitBytes(ctx, r.Artifact, []byte("same"), o)
	if e != nil || !forced.Created || forced.Version.Seq != 2 {
		t.Fatal(forced, e)
	}
	b, e := os.ReadFile(p)
	if e != nil || string(b) != "same" {
		t.Fatal(string(b), e)
	}
}
func TestServiceCreateFailureLeavesNoShellAndPreservesSourceDefaults(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	execFixture(t, s.Store().Pool(), `CREATE TRIGGER reject_initial BEFORE INSERT ON design_versions BEGIN SELECT RAISE(ABORT,'private commit refusal');END`)
	_, e := s.CreateArtifact(ctx, contentInput("html", "Failed", []byte("actual bytes")))
	if e == nil {
		t.Fatal("expected failure")
	}
	var n int
	if e = s.Store().Pool().Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM design_artifacts`).Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if len(drainDesign(sub)) != 0 {
		t.Fatal("failure emitted")
	}
	execFixture(t, s.Store().Pool(), `DROP TRIGGER reject_initial`)
	r := createContent(t, s, "d2", " Empty ", []byte{})
	if r.Version.SizeBytes != 0 || r.Artifact.Title != "Empty" {
		t.Fatal(r)
	}
	_, e = s.CreateArtifact(ctx, contentInput("png", "No bytes", nil))
	errKind(t, e, core.Invalid)
	_, e = s.CreateArtifact(ctx, contentInput("png", "Empty bytes", []byte{}))
	errKind(t, e, core.Invalid)
	if e.Error() != "invalid: png content is empty" {
		t.Fatal(e)
	}
}
func TestServiceOpposingExtractedAndExplicitLinksShareGraphOwnership(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	a := createContent(t, s, "html", "A", []byte("A"))
	b := createContent(t, s, "html", "B", []byte("B"))
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	reports := make(chan LinkReport, 1)
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		r, e := s.CommitBytes(ctx, a.Artifact, []byte(fmt.Sprintf(`<img src="otto://design/%s">`, b.Artifact.ID)), saveOptions(nil, UserAuthor("u1")))
		reports <- r.Links
		errs <- e
	}()
	go func() {
		defer wg.Done()
		<-start
		_, e := s.CreateLink(ctx, b.Artifact, CreateLinkInput{Rel: "embeds", DstKind: "artifact", DstID: a.Artifact.ID}, UserAuthor("u1"))
		errs <- e
	}()
	close(start)
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			errKind(t, e, core.Conflict)
		}
	}
	aout, e := s.Store().LinksOut(ctx, a.Artifact.ID)
	if e != nil {
		t.Fatal(e)
	}
	bout, e := s.Store().LinksOut(ctx, b.Artifact.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(aout)+len(bout) != 1 {
		t.Fatalf("both/neither accepted %#v %#v", aout, bout)
	}
	report := <-reports
	if len(aout) == 0 && len(report.Cycles) != 1 {
		t.Fatal(report)
	}
}
func TestServicePublicationLockCancellationAndAliasesRetainNoWorkers(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	r := createContent(t, s, "html", "Lock", []byte("one"))
	alias := filepath.Join(t.TempDir(), "alias")
	if e := os.Symlink(s.DataDir(), alias); e != nil {
		t.Fatal(e)
	}
	other := NewService(s.Store(), alias, nil)
	g, e := s.LockWorkingCopy(ctx, r.Artifact.ID)
	if e != nil {
		t.Fatal(e)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() {
		_, e := other.CommitBytes(cancelCtx, r.Artifact, []byte("two"), saveOptions(nil, UserAuthor("u1")))
		result <- e
	}()
	cancel()
	select {
	case e := <-result:
		if e != context.Canceled {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel failed to join")
	}
	a := required(t, s.Store(), r.Artifact.ID)
	if *a.HeadVersionID != r.Version.ID {
		t.Fatal(a)
	}
	g.Release()
	g.Release()
	publicationLocks.Lock()
	left := len(publicationLocks.entries)
	publicationLocks.Unlock()
	if left != 0 {
		t.Fatal(left)
	}
	saved, e := other.CommitBytes(ctx, r.Artifact, []byte("three"), saveOptions(nil, UserAuthor("u1")))
	if e != nil || saved.Version.Seq != 2 {
		t.Fatal(saved, e)
	}
}
func TestServiceReadsVersionsDetailsAndSourcePathSemantics(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	r := createContent(t, s, "html", "Detail", []byte("one"))
	other := createContent(t, s, "html", "Other", []byte("other"))
	_, e := s.ResolveVersion(ctx, r.Artifact, other.Version.ID)
	errKind(t, e, core.NotFound)
	for _, v := range []string{"1", "v1", "+1", "v+1", "01"} {
		got, e := s.ResolveVersion(ctx, r.Artifact, v)
		if e != nil || got.ID != r.Version.ID {
			t.Error(v, got, e)
		}
	}
	_, e = s.ResolveVersion(ctx, r.Artifact, "approved")
	errKind(t, e, core.NotFound)
	if p := s.WorkFile(DesignArtifact{ID: "../outside", Format: "html"}); p != nil {
		t.Fatal(p)
	}
	if p := s.WorkFile(DesignArtifact{ID: "nested/ok", Format: "html"}); p == nil {
		t.Fatal("source allows nested lexical id")
	}
	d, e := s.Detail(ctx, r.Artifact)
	if e != nil || d.Content != nil || d.Head == nil || d.ContentVersionID != nil {
		t.Fatal(d, e)
	}
	d, e = s.WithContent(ctx, d, nil)
	if e != nil || d.Content == nil || *d.Content != "one" || d.ContentVersionID == nil || *d.ContentVersionID != r.Version.ID {
		t.Fatal(d, e)
	}
	big := []byte(strings.Repeat("é", MaxDetailContent/2+1))
	saved, e := s.CommitBytes(ctx, r.Artifact, big, saveOptions(nil, UserAuthor("u1")))
	if e != nil {
		t.Fatal(e)
	}
	d, e = s.Detail(ctx, saved.Artifact)
	if e != nil {
		t.Fatal(e)
	}
	d, e = s.WithContent(ctx, d, nil)
	if e != nil || d.Content == nil || len(*d.Content) != MaxDetailContent || !d.ContentTruncated {
		t.Fatal(d, e)
	}
	bin := createContent(t, s, "png", "Image", []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	bd, e := s.Detail(ctx, bin.Artifact)
	if e != nil {
		t.Fatal(e)
	}
	bd, e = s.WithContent(ctx, bd, nil)
	if e != nil || bd.Content != nil || bd.ContentVersionID == nil || bd.WorkPath != nil {
		t.Fatal(bd, e)
	}
}
func TestServiceForkActualBlobProvenanceAndCrossWorkspaceStory(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	source := createContent(t, s, "html", "Source", []byte("fork bytes"))
	execFixture(t, s.Store().Pool(), `INSERT INTO product_stories(id,workspace_id,source_kind,account_id,source_key,title,url,created_by,created_at,updated_at)VALUES('story','different','jira','fixture','KEY-1','Cross story','','u1',?,?)`, fixtureStamp, fixtureStamp)
	in := contentInput("html", "Fork", nil)
	in.DerivedFrom = &ForkFrom{ArtifactID: source.Artifact.ID}
	in.StoryID = str("story")
	fork, e := s.CreateArtifact(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	bytes, e := s.VersionBytes(ctx, fork.Version)
	if e != nil || string(bytes) != "fork bytes" || fork.Version.Message != "Forked from Source v1" {
		t.Fatal(string(bytes), fork, e)
	}
	if !strings.Contains(string(fork.Version.Provenance), source.Version.ID) {
		t.Fatal(string(fork.Version.Provenance))
	}
	links, e := s.Store().LinksOut(ctx, fork.Artifact.ID)
	if e != nil || len(links) != 2 {
		t.Fatal(links, e)
	}
	if len(fork.Artifact.StoryIDs) != 1 || fork.Artifact.StoryIDs[0] != "story" {
		t.Fatal(fork.Artifact.StoryIDs)
	}
	in.Format = "mermaid"
	_, e = s.CreateArtifact(ctx, in)
	errKind(t, e, core.Invalid)
	in.Content = []byte("explicit format conversion")
	if _, e = s.CreateArtifact(ctx, in); e != nil {
		t.Fatal(e)
	}
}
func TestServiceNodeValidationUsesApprovedBeforeHeadEvenLatest(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	target := createContent(t, s, "html", "Target", []byte(`<div id="old">`))
	newer, e := s.CommitBytes(ctx, target.Artifact, []byte(`<div id="new">`), saveOptions(nil, UserAuthor("u1")))
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Store().SetApproved(ctx, target.Artifact.ID, target.Version.ID, "approved"); e != nil {
		t.Fatal(e)
	}
	body := []byte(fmt.Sprintf(`<img src="otto://design/%s@latest#new">`, newer.Artifact.ID))
	r := createContent(t, s, "html", "Consumer", body)
	if len(r.Links.Broken) != 1 || r.Links.Broken[0].Reason != "missing_node" {
		t.Fatal(r.Links)
	}
	body = []byte(fmt.Sprintf(`<img src="otto://design/%s@v2#new">`, newer.Artifact.ID))
	r2, e := s.CommitBytes(ctx, r.Artifact, body, saveOptions(nil, UserAuthor("u1")))
	if e != nil || len(r2.Links.Broken) != 0 {
		t.Fatal(r2, e)
	}
}
func TestServiceOpposingExplicitLinksCannotBothPassCycleValidation(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	a := createContent(t, s, "html", "A", []byte("<p>A</p>"))
	b := createContent(t, s, "html", "B", []byte("<p>B</p>"))
	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, pair := range [][2]DesignArtifact{{a.Artifact, b.Artifact}, {b.Artifact, a.Artifact}} {
		wg.Add(1)
		go func(src, dst DesignArtifact) {
			defer wg.Done()
			<-start
			_, e := s.CreateLink(ctx, src, CreateLinkInput{Rel: "embeds", DstKind: "artifact", DstID: dst.ID}, UserAuthor("u1"))
			errs <- e
		}(pair[0], pair[1])
	}
	close(start)
	wg.Wait()
	close(errs)
	success, conflicts := 0, 0
	for e := range errs {
		if e == nil {
			success++
		} else {
			errKind(t, e, core.Conflict)
			conflicts++
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatal(success, conflicts)
	}
}
func TestServiceRestoreUsesActualBlobAndStaleBase(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	first := createContent(t, s, "html", "Restore", []byte("original"))
	second, e := s.CommitBytes(ctx, first.Artifact, []byte("new"), saveOptions(nil, UserAuthor("u1")))
	if e != nil {
		t.Fatal(e)
	}
	restored, e := s.RestoreVersion(ctx, second.Artifact, first.Version, &second.Version.ID, UserAuthor("u1"), str("   "))
	if e != nil || restored.Version.Kind != "restore" || restored.Version.Message != "Restored v1" || restored.Version.BlobSHA256 != first.Version.BlobSHA256 || restored.Version.Seq != 3 {
		t.Fatal(restored, e)
	}
	if !strings.Contains(string(restored.Version.Provenance), first.Version.ID) {
		t.Fatal(string(restored.Version.Provenance))
	}
	_, e = s.RestoreVersion(ctx, restored.Artifact, first.Version, &first.Version.ID, UserAuthor("u1"), nil)
	errKind(t, e, core.Conflict)
}
func TestServiceConsumerEventsHonorFollowLatestPolicy(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	target := createContent(t, s, "html", "Target", []byte("initial"))
	latest := createContent(t, s, "html", "Latest", []byte(fmt.Sprintf(`<img src="otto://design/%s@latest">`, target.Artifact.ID)))
	approved := createContent(t, s, "html", "Approved", []byte(fmt.Sprintf(`<img src="otto://design/%s">`, target.Artifact.ID)))
	drainDesign(sub)
	saved, e := s.CommitBytes(ctx, target.Artifact, []byte("changed"), saveOptions(nil, UserAuthor("u1")))
	if e != nil {
		t.Fatal(e)
	}
	seenUpdate, seenLatest := false, false
	for _, event := range drainDesign(sub) {
		switch e := event.(type) {
		case events.DesignArtifactUpdated:
			if e.ArtifactID == target.Artifact.ID {
				seenUpdate = true
			}
		case events.DesignLinkUpdated:
			if e.Reason == "target_updated" {
				if !seenUpdate {
					t.Fatal("consumer broadcast preceded committed source update")
				}
				if e.ArtifactID == approved.Artifact.ID {
					t.Fatal("follow approved notified on draft")
				}
				if e.ArtifactID == latest.Artifact.ID && e.TargetVersionID != nil && *e.TargetVersionID == saved.Version.ID && e.TargetArtifactID != nil && *e.TargetArtifactID == target.Artifact.ID && e.LinkID != nil {
					seenLatest = true
				}
			}
		}
	}
	if !seenLatest {
		t.Fatal("latest consumer not notified")
	}
}
func TestServiceLegacyAttachmentResolutionAndMissingNodeModel(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	source := createContent(t, s, "png", "Image", []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	execFixture(t, s.Store().Pool(), `UPDATE design_artifacts SET source_kind='product_attachment',source_id='ATT' WHERE id=?`, source.Artifact.ID)
	r := createContent(t, s, "scene3d", "Legacy", []byte(`{"objects":[{"id":"x","type":"gltf","attachment_id":"ATT"},{"id":"y","type":"gltf","attachment_id":"MISSING"}]}`))
	links, e := s.Store().LinksOut(ctx, r.Artifact.ID)
	if e != nil || len(links) != 2 {
		t.Fatal(links, e)
	}
	known, missing := false, false
	for _, l := range links {
		if l.DstKind == "artifact" && l.DstID == source.Artifact.ID && l.Policy == "follow_approved" {
			known = true
		}
		if l.DstKind == "attachment" && l.DstID == "MISSING" && l.Policy == "follow_latest" && !l.Broken {
			missing = true
		}
	}
	if !known || !missing {
		t.Fatal(links)
	}
	r = createContent(t, s, "html", "Binary node", []byte(fmt.Sprintf(`<img src="otto://design/%s#any-node">`, source.Artifact.ID)))
	if len(r.Links.Broken) != 0 {
		t.Fatal(r.Links)
	}
}
func TestServiceValidationOrderPrecedesPublicationAndNoop(t *testing.T) {
	s, sub := privateService(t)
	ctx := context.Background()
	r := createContent(t, s, "html", "Order", []byte("same"))
	drainDesign(sub)
	o := saveOptions(str("wrong"), Author{Kind: "bad", ID: "u1"})
	o.Kind = "bad"
	_, e := s.CommitBytes(ctx, r.Artifact, []byte{0xff}, o)
	errKind(t, e, core.Conflict)
	o.Base = &r.Version.ID
	_, e = s.CommitBytes(ctx, r.Artifact, []byte{0xff}, o)
	if e == nil || !strings.Contains(e.Error(), "content must be UTF-8") {
		t.Fatal(e)
	}
	o.Validate = false
	_, e = s.CommitBytes(ctx, r.Artifact, []byte("same"), o)
	if e == nil || !strings.Contains(e.Error(), "unknown version kind") {
		t.Fatal(e)
	}
	o.Kind = "autosave"
	_, e = s.CommitBytes(ctx, r.Artifact, []byte("same"), o)
	if e == nil || !strings.Contains(e.Error(), "unknown author kind") {
		t.Fatal(e)
	}
	o.Author = UserAuthor("u1")
	o.Provenance = []byte(`[1]`)
	_, e = s.CommitBytes(ctx, r.Artifact, []byte("same"), o)
	if e == nil || !strings.Contains(e.Error(), "provenance must be a JSON object") {
		t.Fatal(e)
	}
	if len(drainDesign(sub)) != 0 {
		t.Fatal("validation emitted")
	}
	a := required(t, s.Store(), r.Artifact.ID)
	if *a.HeadVersionID != r.Version.ID {
		t.Fatal(a)
	}
}
