package designhall

import (
	"context"
	"fmt"
	"otto/internal/chronotime"
	"strings"
	"testing"
)

func retentionVersion(id string, seq int64, kind string, seconds int64) VersionInfo {
	t, _ := chronotime.ParseRFC3339("2026-09-23T10:00:00Z")
	d, _ := chronotime.DeltaSeconds(seconds)
	at, _ := t.CheckedAdd(d)
	return VersionInfo{ID: id, Seq: seq, Kind: kind, CreatedAt: at}
}
func TestRetentionSquashesWindowsKeepsOtherKinds(t *testing.T) {
	v := []VersionInfo{retentionVersion("a1", 1, "autosave", 0), retentionVersion("a2", 2, "autosave", 60), retentionVersion("a3", 3, "autosave", 120), retentionVersion("n4", 4, "named", 130), retentionVersion("a5", 5, "autosave", 140), retentionVersion("a6", 6, "autosave", 900), retentionVersion("a7", 7, "agent", 950), retentionVersion("a8", 8, "autosave", 960)}
	eq(t, RetentionPlan(v, nil, 600), []string{"a1", "a2"})
}
func TestRetentionProtectedHeadAndUnorderedSequence(t *testing.T) {
	v := []VersionInfo{retentionVersion("a1", 1, "autosave", 0), retentionVersion("a2", 2, "autosave", 10), retentionVersion("a3", 3, "autosave", 20)}
	eq(t, RetentionPlan(v, map[string]bool{"a1": true}, 600), []string{"a2"})
	eq(t, len(RetentionPlan(v[:1], nil, 600)), 0)
	v[0], v[2] = v[2], v[0]
	eq(t, RetentionPlan(v, nil, 600), []string{"a1", "a2"})
}
func TestRetentionConfigToggleAndEnv(t *testing.T) {
	none := SchedulerConfigFromLookup(func(string) (string, bool) { return "", false })
	eq(t, none, SchedulerConfig{WindowSecs: 600, MinAgeSecs: 604800})
	if none.Effective(false) || !none.Effective(true) {
		t.Fatal(none)
	}
	for _, off := range []string{"0", "false", "OFF", " no "} {
		c := SchedulerConfigFromLookup(func(k string) (string, bool) { return off, k == "OTTO_DESIGN_AUTO_PRUNE" })
		if c.Forced == nil || *c.Forced || c.Effective(true) {
			t.Fatal(c)
		}
	}
	for _, on := range []string{"1", "true", "ON", " yes "} {
		c := SchedulerConfigFromLookup(func(k string) (string, bool) { return on, k == "OTTO_DESIGN_AUTO_PRUNE" })
		if !c.Effective(false) {
			t.Fatal(c)
		}
	}
	for _, unknown := range []string{"", "maybe"} {
		c := SchedulerConfigFromLookup(func(k string) (string, bool) { return unknown, k == "OTTO_DESIGN_AUTO_PRUNE" })
		if c.Forced != nil {
			t.Fatal(c)
		}
	}
	c := SchedulerConfigFromLookup(func(k string) (string, bool) {
		switch k {
		case "OTTO_DESIGN_PRUNE_WINDOW_SECS":
			return "120", true
		case "OTTO_DESIGN_PRUNE_MIN_AGE_SECS":
			return "-5", true
		}
		return "", false
	})
	if c.WindowSecs != 120 || c.MinAgeSecs != 604800 {
		t.Fatal(c)
	}
}
func TestRetentionDueAtMostDailyAndNeverOff(t *testing.T) {
	now := chronotime.Now()
	d3, _ := chronotime.DeltaSeconds(-3 * 3600)
	d25, _ := chronotime.DeltaSeconds(-25 * 3600)
	before3, _ := now.CheckedAdd(d3)
	before25, _ := now.CheckedAdd(d25)
	if RetentionDue(false, nil, now) || !RetentionDue(true, nil, now) || RetentionDue(true, &before3, now) || !RetentionDue(true, &before25, now) {
		t.Fatal("cadence")
	}
}
func TestServiceScheduledPreviewManualPassAndStorage(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	r := createContent(t, s, "html", "Sched", []byte("<p>0</p>"))
	a := r.Artifact
	for i := 1; i <= 4; i++ {
		saved, e := s.CommitBytes(ctx, a, []byte(fmt.Sprintf("<p>%d</p>", i)), saveOptions(nil, UserAuthor("u1")))
		if e != nil {
			t.Fatal(e)
		}
		a = saved.Artifact
	}
	before, _ := s.Blobs().Usage(ctx)
	recent, e := s.PruneScheduled(ctx, 600, 86400)
	if e != nil || recent.ArtifactsScanned != 0 || len(recent.Versions) != 0 {
		t.Fatal(recent, e)
	}
	preview, e := s.PruneScheduledPreview(ctx, 600, 0)
	if e != nil || preview.Applied || len(preview.Versions) == 0 || preview.ReclaimableBytes == 0 || preview.ReclaimableBlobs == 0 {
		t.Fatal(preview, e)
	}
	count, _ := s.Blobs().Usage(ctx)
	eq(t, count, before)
	done, e := s.PruneScheduled(ctx, 600, 0)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, done.Versions, preview.Versions)
	eq(t, done.ReclaimableBlobs, preview.ReclaimableBlobs)
	eq(t, done.ReclaimableBytes, preview.ReclaimableBytes)
	if done.ArtifactsScanned != 1 || !done.Applied || len(done.Blobs) == 0 {
		t.Fatal(done)
	}
	count, _ = s.Blobs().Usage(ctx)
	eq(t, count, before-uint64(len(done.Blobs)))
	a = required(t, s.Store(), a.ID)
	_, b, e := s.HeadContent(ctx, a)
	if e != nil || string(b) != "<p>4</p>" {
		t.Fatal(string(b), e)
	}
	report, e := s.RunScheduledOnce(ctx, SchedulerConfig{Forced: func() *bool { x := true; return &x }(), WindowSecs: 600})
	if e != nil || len(report.Versions) != 0 || LastScheduledPrune() == nil {
		t.Fatal(report, e)
	}
	st, e := s.StorageWithConfig(ctx, SchedulerConfig{WindowSecs: 600, MinAgeSecs: 604800})
	if e != nil || st.BlobCount != count || st.VersionCount < 1 || st.AutoTidy {
		t.Fatal(st, e)
	}
	on, e := s.AutoTidySetting(ctx)
	if e != nil || on {
		t.Fatal(on, e)
	}
	if e = s.SetAutoTidy(ctx, true); e != nil {
		t.Fatal(e)
	}
	st, e = s.StorageWithConfig(ctx, SchedulerConfig{WindowSecs: 600, MinAgeSecs: 604800})
	if e != nil || !st.AutoTidy {
		t.Fatal(st, e)
	}
	if e = s.SetAutoTidy(ctx, false); e != nil {
		t.Fatal(e)
	}
	on, e = s.AutoTidySetting(ctx)
	if e != nil || on {
		t.Fatal(on, e)
	}
}
func TestServiceForkStorySearchAndOptInPrune(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	src := createContent(t, s, "mermaid", "Checkout flow", []byte("flowchart TD\n Pay --> Done\n"))
	in := contentInput("mermaid", "Checkout v2", nil)
	in.DerivedFrom = &ForkFrom{ArtifactID: src.Artifact.ID}
	fork, e := s.CreateArtifact(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	_, b, e := s.HeadContent(ctx, fork.Artifact)
	if e != nil || !strings.Contains(string(b), "Pay --> Done") {
		t.Fatal(string(b), e)
	}
	out, e := s.Store().LinksOut(ctx, fork.Artifact.ID)
	if e != nil {
		t.Fatal(e)
	}
	pinned := false
	for _, l := range out {
		if l.Rel == "derived_from" && l.Policy == "pinned" && l.PinnedVersionID != nil {
			pinned = true
		}
	}
	if !pinned {
		t.Fatal(out)
	}
	hits, e := s.Store().Search(ctx, "checkout", ArtifactFilter{})
	if e != nil || len(hits) != 2 {
		t.Fatal(hits, e)
	}
	a := src.Artifact
	for _, body := range []string{"flowchart TD\n A\n", "flowchart TD\n B\n", "flowchart TD\n C\n"} {
		saved, e := s.CommitBytes(ctx, a, []byte(body), saveOptions(nil, UserAuthor("u1")))
		if e != nil {
			t.Fatal(e)
		}
		a = saved.Artifact
	}
	dry, e := s.Prune(ctx, &src.Artifact.ID, false, 600)
	if e != nil || dry.Applied || len(dry.Versions) != 2 {
		t.Fatal(dry, e)
	}
	versions, e := s.Store().ListVersions(ctx, src.Artifact.ID, nil, 0, 0)
	if e != nil || len(versions) != 4 {
		t.Fatal(versions, e)
	}
	done, e := s.Prune(ctx, &src.Artifact.ID, true, 600)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, done.Versions, dry.Versions)
	versions, e = s.Store().ListVersions(ctx, src.Artifact.ID, nil, 0, 0)
	if e != nil || len(versions) != 2 {
		t.Fatal(versions, e)
	}
	v, e := s.Store().GetVersionBySeq(ctx, src.Artifact.ID, 1)
	if e != nil || v == nil {
		t.Fatal(v, e)
	}
}
func TestRetentionGlobalDryRunDeduplicatesSharedDoomedBlobs(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	for _, title := range []string{"A", "B"} {
		r := createContent(t, s, "html", title, []byte("named "+title))
		v, e := s.CommitBytes(ctx, r.Artifact, []byte("shared doomed"), saveOptions(nil, UserAuthor("u1")))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.CommitBytes(ctx, v.Artifact, []byte("head "+title), saveOptions(nil, UserAuthor("u1"))); e != nil {
			t.Fatal(e)
		}
	}
	orphan := mustPut(t, s.Blobs(), []byte("leftover"))
	dry, e := s.Prune(ctx, nil, false, 600)
	if e != nil || dry.Applied || len(dry.Versions) != 2 || dry.ReclaimableBlobs != 1 || dry.ReclaimableBytes != uint64(len("shared doomed")) {
		t.Fatal(dry, e)
	}
	if !s.Blobs().Exists(ctx, SHA256Hex([]byte("shared doomed"))) || !s.Blobs().Exists(ctx, orphan) {
		t.Fatal("dry run deleted")
	}
	done, e := s.Prune(ctx, nil, true, 600)
	if e != nil || len(done.Versions) != 2 || done.ReclaimableBlobs != 2 || done.ReclaimableBytes != dry.ReclaimableBytes {
		t.Fatal(done, e)
	}
	if s.Blobs().Exists(ctx, SHA256Hex([]byte("shared doomed"))) || s.Blobs().Exists(ctx, orphan) {
		t.Fatal("applied pass failed")
	}
}
