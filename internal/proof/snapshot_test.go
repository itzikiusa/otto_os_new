package proof

import (
	"context"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func TestSourceSnapshotMetadataListingAndImmutableEvidence(t *testing.T) {
	s, _, _ := proofFixture(t)
	ctx := context.Background()
	p, e := s.Gate(ctx, WorkItemManual, "snap", "ws", "snapshot", "u")
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.UpsertContentArtifact(ctx, p, ArtifactLog, "body", strings.Repeat("é", SnapshotArtifactCap), ArtifactInfo, nil, "u")
	if e != nil {
		t.Fatal(e)
	}
	p, e = s.RecomputeAndEmit(ctx, p.ID)
	if e != nil {
		t.Fatal(e)
	}
	first, e := s.CreateSnapshot(ctx, p, "first", "u")
	if e != nil || first.Seq != 1 || first.ReportMD == "" || first.ReportHTML == "" {
		t.Fatal(first, e)
	}
	raw, e := orderedjson.Decode([]byte(first.BundleJSON))
	if e != nil {
		t.Fatal(e)
	}
	actual, e := BundleSHA256(raw)
	if e != nil || actual != first.SHA256 {
		t.Fatal("snapshot hash not real captured bundle", e)
	}
	if !strings.Contains(first.BundleJSON, "truncated in snapshot") || !strings.Contains(first.BundleJSON, *a.ContentSHA256) {
		t.Fatal("snapshot lost capped evidence/full stored hash")
	}
	if _, e = s.UpsertContentArtifact(ctx, p, ArtifactLog, "body", "changed", ArtifactInfo, nil, "u"); e != nil {
		t.Fatal(e)
	}
	second, e := s.CreateSnapshot(ctx, p, "second", "u")
	if e != nil || second.Seq != 2 || second.SHA256 == first.SHA256 {
		t.Fatal("snapshot sequence/evidence unchanged", second, e)
	}
	frozen, e := s.Repository().GetSnapshot(ctx, first.ID)
	if e != nil || frozen.BundleJSON != first.BundleJSON || frozen.ReportMD != first.ReportMD || frozen.SHA256 != first.SHA256 {
		t.Fatal("prior snapshot mutated", e)
	}
	list, e := s.Repository().ListSnapshots(ctx, p.ID)
	if e != nil || len(list) != 2 || list[0].ID != second.ID || list[1].ID != first.ID {
		t.Fatal(list, e)
	}
	for _, row := range list {
		if row.BundleJSON != "" || row.ReportMD != "" || row.ReportHTML != "" {
			t.Fatal("snapshot listing loaded bodies")
		}
	}
}
