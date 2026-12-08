package proof

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSourceSevenPackKeysetWalk(t *testing.T) {
	s, _, _ := proofFixture(t)
	r := s.Repository()
	ctx := context.Background()
	for i := 0; i < 7; i++ {
		if _, e := r.CreatePack(ctx, "ws", WorkItemManual, fmt.Sprintf("w%d", i), "t", "u", nil); e != nil {
			t.Fatal(e)
		}
	}
	limit := uint32(3)
	seen := []string{}
	var cursor *PackCursor
	for {
		page, next, e := r.ListPacksPage(ctx, "ws", PackFilter{Limit: &limit, After: cursor})
		if e != nil {
			t.Fatal(e)
		}
		for _, p := range page {
			seen = append(seen, p.ID)
		}
		if next == nil {
			break
		}
		cursor = next
	}
	all, e := r.ListPacks(ctx, "ws", nil, nil, nil)
	if e != nil || len(seen) != 7 || len(all) != len(seen) {
		t.Fatal(len(seen), len(all), e)
	}
	for i, p := range all {
		if seen[i] != p.ID {
			t.Fatal("keyset ordering differs from full query")
		}
	}
}
func TestSourceArchiveOnlyStaleEmptySessionAndSelfHealingTriggers(t *testing.T) {
	s, store, _ := proofFixture(t)
	r := s.Repository()
	ctx := context.Background()
	mk := func(item string, k WorkItemKind) Pack {
		p, e := r.CreatePack(ctx, "ws", k, item, "t", "u", nil)
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	stale := mk("s-stale", WorkItemSession)
	withEvidence := mk("s-evidence", WorkItemSession)
	manual := mk("m-stale", WorkItemManual)
	fresh := mk("s-fresh", WorkItemSession)
	if _, e := r.AddArtifact(ctx, withEvidence.ID, "ws", ArtifactDiff, "diff", stringPtr("x"), ArtifactInfo, map[string]any{}, "u"); e != nil {
		t.Fatal(e)
	}
	if _, e := store.Writer.ExecContext(ctx, "UPDATE proof_packs SET updated_at='2020-01-01T00:00:00Z' WHERE id!=?", fresh.ID); e != nil {
		t.Fatal(e)
	}
	cutoff := "2025-01-01T00:00:00Z"
	if n, e := r.ArchiveStaleSessionPacks(ctx, "ws", cutoff, false); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	all, e := r.ListPacks(ctx, "ws", nil, nil, nil)
	if e != nil || len(all) != 4 {
		t.Fatal(len(all), e)
	}
	if n, e := r.ArchiveStaleSessionPacks(ctx, "ws", cutoff, true); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	live, e := r.ListPacks(ctx, "ws", nil, nil, nil)
	if e != nil || len(live) != 3 {
		t.Fatal(len(live), e)
	}
	for _, p := range live {
		if p.ID == stale.ID {
			t.Fatal("archived stale session visible")
		}
	}
	all, _, e = r.ListPacksPage(ctx, "ws", PackFilter{IncludeArchived: true})
	if e != nil || len(all) != 4 {
		t.Fatal(len(all), e)
	}
	scoped, e := r.ListPacksForWorkItems(ctx, "ws", []WorkItemRef{{"session", "s-stale"}, {"session", "s-fresh"}})
	if e != nil || len(scoped) != 1 || scoped[0].ID != fresh.ID {
		t.Fatal(scoped, e)
	}
	p, e := r.GetPack(ctx, stale.ID)
	if e != nil || p.ArchivedAt == nil {
		t.Fatal(p, e)
	}
	p, e = r.GetPack(ctx, manual.ID)
	if e != nil || p.ArchivedAt != nil {
		t.Fatal(p, e)
	}
	if n, e := r.ArchiveStaleSessionPacks(ctx, "ws", cutoff, true); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if e = r.SetStatusRisk(ctx, stale.ID, StatusMissing, 0); e != nil {
		t.Fatal(e)
	}
	p, e = r.GetPack(ctx, stale.ID)
	if e != nil || p.ArchivedAt != nil {
		t.Fatal(p, e)
	}
	all, e = r.ListPacks(ctx, "ws", nil, nil, nil)
	if e != nil || len(all) != 4 {
		t.Fatal(len(all), e)
	}
	if _, e := store.Writer.ExecContext(ctx, "UPDATE proof_packs SET updated_at='2020-01-01T00:00:00Z' WHERE id=?", stale.ID); e != nil {
		t.Fatal(e)
	}
	if n, e := r.ArchiveStaleSessionPacks(ctx, "ws", cutoff, true); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	if _, e := r.AddArtifact(ctx, stale.ID, "ws", ArtifactLog, "log", stringPtr("y"), ArtifactInfo, map[string]any{}, "u"); e != nil {
		t.Fatal(e)
	}
	p, e = r.GetPack(ctx, stale.ID)
	if e != nil || p.ArchivedAt != nil {
		t.Fatal(p, e)
	}
}
func TestSourceMetadataPreviewTwentyThousandBytes(t *testing.T) {
	s, _, _ := proofFixture(t)
	r := s.Repository()
	ctx := context.Background()
	p, e := r.CreatePack(ctx, "ws", WorkItemManual, "w", "t", "u", nil)
	if e != nil {
		t.Fatal(e)
	}
	big := strings.Repeat("é", 10000)
	if _, e = r.AddArtifact(ctx, p.ID, "ws", ArtifactDiff, "diff", &big, ArtifactInfo, map[string]any{}, "u"); e != nil {
		t.Fatal(e)
	}
	meta, e := r.ListArtifactsMeta(ctx, p.ID)
	if e != nil || len(meta) != 1 || meta[0].ContentRef != nil {
		t.Fatal(meta, e)
	}
	preview, e := r.ListArtifactsPreview(ctx, p.ID, 100)
	if e != nil || len(preview) != 1 || preview[0].Artifact.ContentRef == nil || utf8.RuneCountInString(*preview[0].Artifact.ContentRef) != 100 || preview[0].ContentLen != 20000 {
		t.Fatal(preview, e)
	}
	grouped, e := r.ArtifactsMetaForPacks(ctx, []string{p.ID})
	if e != nil || len(grouped[p.ID]) != 1 {
		t.Fatal(grouped, e)
	}
}
func TestSourceSnapshotListingIsMetadataOnly(t *testing.T) {
	s, _, _ := proofFixture(t)
	r := s.Repository()
	ctx := context.Background()
	p, e := r.CreatePack(ctx, "ws", WorkItemManual, "w", "t", "u", nil)
	if e != nil {
		t.Fatal(e)
	}
	row, e := r.CreateSnapshot(ctx, Snapshot{ProofPackID: p.ID, WorkspaceID: "ws", SHA256: "sha", Status: "passed", DoneScore: 1, RiskScore: 2, BundleJSON: `{"big":1}`, ReportMD: "# md", ReportHTML: "<p>", Note: "n", CreatedBy: "u"})
	if e != nil || row.BundleJSON != `{"big":1}` {
		t.Fatal(row, e)
	}
	list, e := r.ListSnapshots(ctx, p.ID)
	if e != nil || len(list) != 1 || list[0].ID != row.ID || list[0].BundleJSON != "" || list[0].ReportHTML != "" || list[0].Note != "n" {
		t.Fatal(list, e)
	}
}
