package proof

import (
	"bytes"
	"context"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func TestSourceStorageTablesAndPackCRUDEnsureStatusWaiver(t *testing.T) {
	s, store, _ := proofFixture(t)
	ctx := context.Background()
	r := s.Repository()
	for _, table := range []string{"proof_packs", "proof_artifacts"} {
		var n int
		if e := store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n); e != nil || n != 0 {
			t.Fatal(table, n, e)
		}
	}
	p, e := r.CreatePack(ctx, "w1", WorkItemSession, "sess-1", "My task", "u1", nil)
	if e != nil || p.Status != StatusMissing || p.WorkItemKind != WorkItemSession {
		t.Fatal(p, e)
	}
	found, e := r.FindByWorkItem(ctx, WorkItemSession, "sess-1")
	if e != nil || found == nil || found.ID != p.ID {
		t.Fatal(found, e)
	}
	again, e := r.EnsurePack(ctx, "w1", WorkItemSession, "sess-1", "x", "u1")
	if e != nil || again.ID != p.ID {
		t.Fatal(again, e)
	}
	all, e := r.ListPacks(ctx, "w1", nil, nil, nil)
	if e != nil || len(all) != 1 {
		t.Fatal(len(all), e)
	}
	if e = r.SetStatusRisk(ctx, p.ID, StatusPartial, 42); e != nil {
		t.Fatal(e)
	}
	p, e = r.GetPack(ctx, p.ID)
	if e != nil || p.Status != StatusPartial || p.RiskScore != 42 {
		t.Fatal(p, e)
	}
	if e = r.Waive(ctx, p.ID, "u1", "manually verified"); e != nil {
		t.Fatal(e)
	}
	p, e = r.GetPack(ctx, p.ID)
	if e != nil || p.Status != StatusWaived || p.WaivedBy == nil || *p.WaivedBy != "u1" {
		t.Fatal(p, e)
	}
}
func TestSourceArtifactCRUDUpsertAndCascades(t *testing.T) {
	s, _, _ := proofFixture(t)
	ctx := context.Background()
	r := s.Repository()
	p, e := r.CreatePack(ctx, "w1", WorkItemSession, "sess-2", "t", "u1", nil)
	if e != nil {
		t.Fatal(e)
	}
	for i, status := range []ArtifactStatus{ArtifactFailed, ArtifactPassed} {
		content := "FAILED"
		code := 101
		if i == 1 {
			content = "ok"
			code = 0
		}
		if _, e := r.UpsertArtifactByTitle(ctx, p.ID, "w1", ArtifactCommand, "cargo test", &content, status, map[string]any{"exit_code": code}, "otto"); e != nil {
			t.Fatal(e)
		}
		arts, e := r.ListArtifacts(ctx, p.ID)
		if e != nil || len(arts) != 1 || arts[0].Status != status {
			t.Fatal("source rerun replacement", arts, e)
		}
	}
	manual, e := r.AddArtifact(ctx, p.ID, "w1", ArtifactSelfReview, "Agent self-review", stringPtr("looks safe"), ArtifactInfo, map[string]any{}, "u1")
	if e != nil {
		t.Fatal(e)
	}
	arts, e := r.ListArtifacts(ctx, p.ID)
	if e != nil || len(arts) != 2 {
		t.Fatal(len(arts), e)
	}
	if e = r.DeleteArtifact(ctx, manual.ID); e != nil {
		t.Fatal(e)
	}
	arts, e = r.ListArtifacts(ctx, p.ID)
	if e != nil || len(arts) != 1 {
		t.Fatal(len(arts), e)
	}
	if e = r.DeletePack(ctx, p.ID); e != nil {
		t.Fatal(e)
	}
	arts, e = r.ListArtifacts(ctx, p.ID)
	if e != nil || len(arts) != 0 {
		t.Fatal("artifact cascade failed", len(arts), e)
	}
}
func TestSourceStorageFiltersChildrenAndV2IntegrityColumns(t *testing.T) {
	s, _, _ := proofFixture(t)
	ctx := context.Background()
	r := s.Repository()
	parent, e := r.CreatePack(ctx, "w1", WorkItemGoalLoop, "loop-1", "Goal", "u1", nil)
	if e != nil {
		t.Fatal(e)
	}
	child, e := r.CreatePack(ctx, "w1", WorkItemSession, "sess-3", "child", "u1", &parent.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.CreatePack(ctx, "w1", WorkItemReview, "rev-1", "rev", "u1", nil); e != nil {
		t.Fatal(e)
	}
	sessions, e := r.ListPacks(ctx, "w1", nil, stringPtr("session"), nil)
	if e != nil || len(sessions) != 1 {
		t.Fatal(len(sessions), e)
	}
	children, e := r.ListChildren(ctx, parent.ID)
	if e != nil || len(children) != 1 || children[0].WorkItemID != "sess-3" {
		t.Fatal(children, e)
	}
	if child.DoneScore != 0 || child.RepoID != nil || child.PRNumber != nil || child.WaivedAt != nil {
		t.Fatal("v2 defaults", child)
	}
	if e = r.SetRepoLink(ctx, child.ID, stringPtr("repo-1"), nil); e != nil {
		t.Fatal(e)
	}
	pr := int64(42)
	if e = r.SetRepoLink(ctx, child.ID, nil, &pr); e != nil {
		t.Fatal(e)
	}
	linked, e := r.GetPack(ctx, child.ID)
	if e != nil || linked.RepoID == nil || *linked.RepoID != "repo-1" || linked.PRNumber == nil || *linked.PRNumber != 42 {
		t.Fatal(linked, e)
	}
	if e = r.SetStatusRiskDone(ctx, child.ID, StatusPartial, 30, 58); e != nil {
		t.Fatal(e)
	}
	linked, e = r.GetPack(ctx, child.ID)
	if e != nil || linked.DoneScore != 58 || linked.RiskScore != 30 {
		t.Fatal(linked, e)
	}
	a, e := r.AddArtifact(ctx, child.ID, "w1", ArtifactLog, "log", stringPtr("hello world"), ArtifactInfo, map[string]any{"ref_kind": "inline"}, "otto")
	if e != nil || a.ContentSHA256 == nil || *a.ContentSHA256 != ContentSHA256("hello world") {
		t.Fatal(a, e)
	}
	url, e := r.AddArtifact(ctx, child.ID, "w1", ArtifactCI, "CI", stringPtr("https://ci.example/123"), ArtifactPassed, map[string]any{"ref_kind": "url"}, "otto")
	if e != nil || url.ContentSHA256 != nil {
		t.Fatal(url, e)
	}
	if e = r.Waive(ctx, child.ID, "human-1", "reviewed end to end"); e != nil {
		t.Fatal(e)
	}
	linked, e = r.GetPack(ctx, child.ID)
	if e != nil || linked.WaivedAt == nil || linked.WaivedBy == nil || *linked.WaivedBy != "human-1" {
		t.Fatal(linked, e)
	}
}
func TestSourceStorageSnapshotAndBlobRoundtripsCascade(t *testing.T) {
	s, _, _ := proofFixture(t)
	ctx := context.Background()
	r := s.Repository()
	p, e := r.CreatePack(ctx, "w1", WorkItemSession, "sess-snap", "t", "u1", nil)
	if e != nil {
		t.Fatal(e)
	}
	first, e := r.CreateSnapshot(ctx, Snapshot{ProofPackID: p.ID, WorkspaceID: "w1", SHA256: "sha-a", Status: "passed", DoneScore: 90, RiskScore: 10, BundleJSON: "{}", ReportMD: "# md", ReportHTML: "<html>", Note: "first", CreatedBy: "u1"})
	if e != nil {
		t.Fatal(e)
	}
	second, e := r.CreateSnapshot(ctx, Snapshot{ProofPackID: p.ID, WorkspaceID: "w1", SHA256: "sha-b", Status: "passed", DoneScore: 95, RiskScore: 8, BundleJSON: "{}", ReportMD: "# md2", ReportHTML: "<html2>", Note: "second", CreatedBy: "u1"})
	if e != nil || first.Seq != 1 || second.Seq != 2 {
		t.Fatal(first.Seq, second.Seq, e)
	}
	list, e := r.ListSnapshots(ctx, p.ID)
	if e != nil || len(list) != 2 || list[0].Seq != 2 {
		t.Fatal(list, e)
	}
	got, e := r.GetSnapshot(ctx, first.ID)
	if e != nil || got.SHA256 != "sha-a" || got.ReportMD != "# md" || got.Note != "first" {
		t.Fatal(got, e)
	}
	if e = r.DeletePack(ctx, p.ID); e != nil {
		t.Fatal(e)
	}
	list, e = r.ListSnapshots(ctx, p.ID)
	if e != nil || len(list) != 0 {
		t.Fatal("snapshot cascade", len(list), e)
	}
	p, e = r.CreatePack(ctx, "w1", WorkItemManual, "sess-blob", "t", "u1", nil)
	if e != nil {
		t.Fatal(e)
	}
	art, e := r.AddArtifact(ctx, p.ID, "w1", ArtifactScreenshot, "shot", stringPtr("blob:pending"), ArtifactInfo, map[string]any{"ref_kind": "blob"}, "u1")
	if e != nil {
		t.Fatal(e)
	}
	data := []byte{0x89, 0x50, 0x4e, 0x47, 1, 2, 3}
	sha := BytesSHA256(data)
	if _, e = r.AddBlob(ctx, art.ID, "w1", sha, "image/png", data); e != nil {
		t.Fatal(e)
	}
	blob, e := r.BlobForArtifact(ctx, art.ID)
	if e != nil || blob == nil || !bytes.Equal(blob.Data, data) || blob.MIME != "image/png" || blob.SizeBytes != int64(len(data)) || blob.SHA256 != sha {
		t.Fatal("blob roundtrip", e)
	}
	if e = r.DeleteArtifact(ctx, art.ID); e != nil {
		t.Fatal(e)
	}
	blob, e = r.BlobForArtifact(ctx, art.ID)
	if e != nil || blob != nil {
		t.Fatal("blob cascade", e)
	}
}
func TestSourceBadgeProjectionMatchesFullArtifactsWithoutContentOrWorkspaceLeak(t *testing.T) {
	s, _, _ := proofFixture(t)
	ctx := context.Background()
	r := s.Repository()
	a, e := r.CreatePack(ctx, "w1", WorkItemSession, "s-a", "a", "u1", nil)
	if e != nil {
		t.Fatal(e)
	}
	b, e := r.CreatePack(ctx, "w1", WorkItemSession, "s-b", "b", "u1", nil)
	if e != nil {
		t.Fatal(e)
	}
	other, e := r.CreatePack(ctx, "w2", WorkItemSession, "s-c", "c", "u1", nil)
	if e != nil {
		t.Fatal(e)
	}
	big := strings.Repeat("x", 512*1024)
	for _, row := range []struct {
		pack, workspace string
		kind            ArtifactKind
		title           string
		status          ArtifactStatus
		metadata        any
	}{{a.ID, "w1", ArtifactDiff, "diff", ArtifactInfo, map[string]any{"risky_files": []any{"m.sql"}}}, {a.ID, "w1", ArtifactCommand, "cargo test", ArtifactPassed, map[string]any{}}, {b.ID, "w1", ArtifactCI, "ci", ArtifactFailed, map[string]any{}}, {other.ID, "w2", ArtifactCommand, "npm test", ArtifactFailed, map[string]any{}}} {
		if _, e := r.AddArtifact(ctx, row.pack, row.workspace, row.kind, row.title, &big, row.status, row.metadata, "u1"); e != nil {
			t.Fatal(e)
		}
	}
	groups, e := r.BadgeArtifacts(ctx, "w1")
	if e != nil || len(groups) != 2 {
		t.Fatal("other workspace leaked", len(groups), e)
	}
	for _, id := range []string{a.ID, b.ID} {
		full, e := r.ListArtifacts(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		narrow := groups[id]
		if len(narrow) != len(full) {
			t.Fatal(len(narrow), len(full))
		}
		for i, n := range narrow {
			f := full[i]
			nm, _ := orderedjson.Marshal(n.Metadata)
			fm, _ := orderedjson.Marshal(f.Metadata)
			if n.ID != f.ID || n.Kind != f.Kind || n.Status != f.Status || n.Title != f.Title || !bytes.Equal(nm, fm) || n.ContentRef != nil || f.ContentRef == nil {
				t.Fatal("narrow read changed metadata or read content")
			}
		}
	}
	none, e := r.BadgeArtifacts(ctx, "w-none")
	if e != nil || len(none) != 0 {
		t.Fatal(none, e)
	}
}
