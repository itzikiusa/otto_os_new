package proof

import (
	"context"
	"strings"
	"testing"
)

func TestSourcePackKeysetAndArchivedRowsSelfHeal(t *testing.T) {
	s, store, _ := proofFixture(t)
	r := s.Repository()
	ctx := context.Background()
	packs := []Pack{}
	for _, item := range []string{"old", "middle", "new"} {
		p, e := s.Gate(ctx, WorkItemSession, item, "ws", item, "u")
		if e != nil {
			t.Fatal(e)
		}
		packs = append(packs, p)
	}
	for i, p := range packs {
		_, e := store.Writer.ExecContext(ctx, "UPDATE proof_packs SET updated_at=? WHERE id=?", []string{"2020-01-01T00:00:00Z", "2020-01-02T00:00:00Z", "2026-01-01T00:00:00Z"}[i], p.ID)
		if e != nil {
			t.Fatal(e)
		}
	}
	limit := uint32(1)
	page, next, e := r.ListPacksPage(ctx, "ws", PackFilter{Limit: &limit})
	if e != nil || len(page) != 1 || page[0].ID != packs[2].ID || next == nil {
		t.Fatal(page, next, e)
	}
	second, next2, e := r.ListPacksPage(ctx, "ws", PackFilter{Limit: &limit, After: next})
	if e != nil || len(second) != 1 || second[0].ID != packs[1].ID || next2 == nil {
		t.Fatal(second, next2, e)
	}
	if n, e := r.ArchiveStaleSessionPacks(ctx, "ws", "2025-01-01T00:00:00Z", false); e != nil || n != 2 {
		t.Fatal(n, e)
	}
	if n, e := r.ArchiveStaleSessionPacks(ctx, "ws", "2025-01-01T00:00:00Z", true); e != nil || n != 2 {
		t.Fatal(n, e)
	}
	live, _, e := r.ListPacksPage(ctx, "ws", PackFilter{})
	if e != nil || len(live) != 1 {
		t.Fatal("archived visible by default", live, e)
	}
	all, _, e := r.ListPacksPage(ctx, "ws", PackFilter{IncludeArchived: true})
	if e != nil || len(all) != 3 {
		t.Fatal(all, e)
	}
	if e = r.UpdateMeta(ctx, packs[0].ID, nil, stringPtr("reopened")); e != nil {
		t.Fatal(e)
	}
	fresh, e := r.GetPack(ctx, packs[0].ID)
	if e != nil || fresh.ArchivedAt != nil {
		t.Fatal("update did not unarchive", fresh, e)
	}
	if _, e = s.UpsertContentArtifact(ctx, packs[1], ArtifactLog, "evidence", "captured", ArtifactInfo, nil, "u"); e != nil {
		t.Fatal(e)
	}
	fresh, e = r.GetPack(ctx, packs[1].ID)
	if e != nil || fresh.ArchivedAt != nil {
		t.Fatal("new evidence did not unarchive", fresh, e)
	}
}
func TestSourceArtifactMetadataAndCharacterPreviewProjections(t *testing.T) {
	s, _, _ := proofFixture(t)
	ctx := context.Background()
	p, e := s.Gate(ctx, WorkItemManual, "a", "ws", "m", "u")
	if e != nil {
		t.Fatal(e)
	}
	content := strings.Repeat("é", 100)
	a, e := s.UpsertContentArtifact(ctx, p, ArtifactLog, "payload", content, ArtifactInfo, nil, "u")
	if e != nil {
		t.Fatal(e)
	}
	meta, e := s.Repository().ListArtifactsMeta(ctx, p.ID)
	if e != nil || len(meta) != 1 || meta[0].ContentRef != nil || meta[0].ContentSHA256 == nil || *meta[0].ContentSHA256 != *a.ContentSHA256 {
		t.Fatal("metadata projection loaded content or lost integrity", meta, e)
	}
	preview, e := s.Repository().ListArtifactsPreview(ctx, p.ID, 5)
	if e != nil || len(preview) != 1 || preview[0].ContentLen != 200 || preview[0].Artifact.ContentRef == nil || *preview[0].Artifact.ContentRef != "ééééé" {
		t.Fatal("SQLite character preview/source byte length", preview, e)
	}
}
func TestRealRepoPolicyStrengthensAndWaiverPersists(t *testing.T) {
	s, store, _ := proofFixture(t)
	ctx := context.Background()
	p, e := s.Gate(ctx, WorkItemReview, "pol", "ws", "review", "u")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.UpsertContentArtifact(ctx, p, ArtifactReview, "review", "clear", ArtifactPassed, nil, "otto"); e != nil {
		t.Fatal(e)
	}
	// Repo lookup failure remains source best-effort default, not an empty policy
	// callback claiming a real repo config was loaded.
	if e = s.Repository().SetRepoLink(ctx, p.ID, stringPtr("unknown"), nil); e != nil {
		t.Fatal(e)
	}
	p, e = s.RecomputeAndEmit(ctx, p.ID)
	if e != nil || p.Status != StatusPassed {
		t.Fatal(p, e)
	}
	_, e = store.Writer.ExecContext(ctx, "INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','private','/synthetic/no-execution','2026-01-01T00:00:00Z')")
	if e != nil {
		t.Fatal(e)
	}
	_, e = store.Writer.ExecContext(ctx, "INSERT INTO repos(id,workspace_id,name,path,created_at,proof_config_json) VALUES('repo','ws','private','/synthetic/no-execution','2026-01-01T00:00:00Z','{\"require_ci\":true}')")
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Repository().SetRepoLink(ctx, p.ID, stringPtr("repo"), nil); e != nil {
		t.Fatal(e)
	}
	p, e = s.RecomputeAndEmit(ctx, p.ID)
	if e != nil || p.Status != StatusPartial {
		t.Fatal("real repo policy bypassed", p, e)
	}
	if e = s.Repository().Waive(ctx, p.ID, "human", "accepted without CI"); e != nil {
		t.Fatal(e)
	}
	p, e = s.RecomputeAndEmit(ctx, p.ID)
	if e != nil || p.Status != StatusWaived || p.DoneScore != 100 || p.WaivedAt == nil {
		t.Fatal("human waiver lost", p, e)
	}
}
func stringPtr(s string) *string { return &s }
