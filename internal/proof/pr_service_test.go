package proof

import (
	"context"
	"strings"
	"testing"
)

func TestSourcePRCheckPersistsRealEvidenceAndRedacts(t *testing.T) {
	s, _, _ := proofFixture(t)
	ctx := context.Background()
	pack, err := s.Gate(ctx, WorkItemManual, "pr", "ws", "PR", "alice")
	if err != nil {
		t.Fatal(err)
	}
	report, err := s.RunPRCheckFrom(ctx, pack, "Fix the bug", "All tests pass now and CI is green. Authorization: Bearer abcdef0123456789ABCDEF0123456789", nil, nil, "alice")
	if err != nil || !report.HardFail {
		t.Fatal(report, err)
	}
	arts, err := s.Repository().ListArtifacts(ctx, pack.ID)
	if err != nil || len(arts) != 1 || arts[0].Kind != ArtifactPRCheck || arts[0].Status != ArtifactFailed || arts[0].CreatedBy != "alice" || arts[0].ContentRef == nil || strings.Contains(*arts[0].ContentRef, "abcdef0123456789ABCDEF0123456789") {
		t.Fatal(arts, err)
	}
	updated, err := s.Repository().GetPack(ctx, pack.ID)
	if err != nil || updated.Status != StatusFailed {
		t.Fatal(updated, err)
	}
}
