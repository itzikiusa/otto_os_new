package proof

import "testing"

func testArt(kind ArtifactKind, title string, status ArtifactStatus, meta any) Artifact {
	if meta == nil {
		meta = map[string]any{}
	}
	return Artifact{Kind: kind, Title: title, Status: status, Metadata: meta, CreatedBy: "otto"}
}
func TestSourceStatusRequiredEvidenceAndNoopCannotPass(t *testing.T) {
	diff := testArt(ArtifactDiff, "diff", ArtifactInfo, map[string]any{})
	test := testArt(ArtifactCommand, "cargo test --workspace", ArtifactPassed, map[string]any{})
	for _, tc := range []struct {
		name string
		kind WorkItemKind
		arts []Artifact
		want ProofStatus
	}{
		{"status_missing_when_no_artifacts", WorkItemSession, nil, StatusMissing},
		{"code_change_diff_only", WorkItemSession, []Artifact{diff}, StatusPartial},
		{"status_failed_on_any_failure", WorkItemSession, []Artifact{diff, testArt(ArtifactCommand, "cargo test", ArtifactFailed, nil)}, StatusFailed},
		{"code_change_diff_and_test", WorkItemSession, []Artifact{diff, test}, StatusPassed},
		{"passed_is_not_gameable_by_noop_command", WorkItemSession, []Artifact{diff, testArt(ArtifactCommand, "true", ArtifactPassed, map[string]any{})}, StatusPartial},
		{"review_passed_with_review_artifact", WorkItemReview, []Artifact{testArt(ArtifactReview, "review", ArtifactPassed, nil)}, StatusPassed},
		{"review_unresolved", WorkItemReview, []Artifact{testArt(ArtifactReview, "review", ArtifactFailed, nil)}, StatusFailed},
		{"workflow_pending_approval", WorkItemWorkflowRun, []Artifact{testArt(ArtifactLog, "node", ArtifactPassed, nil), testArt(ArtifactApproval, "approval", ArtifactPending, nil)}, StatusPartial},
		{"workflow_passed_approval", WorkItemWorkflowRun, []Artifact{testArt(ArtifactLog, "node", ArtifactPassed, nil), testArt(ArtifactApproval, "approval", ArtifactPassed, nil)}, StatusPassed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := DeriveStatus(Pack{WorkItemKind: tc.kind}, tc.arts); got != tc.want {
				t.Fatal(got, tc.want)
			}
		})
	}
	waived := "user"
	if got := DeriveStatus(Pack{WorkItemKind: WorkItemSession, WaivedBy: &waived}, []Artifact{testArt(ArtifactCommand, "cargo test", ArtifactFailed, nil)}); got != StatusWaived {
		t.Fatal("source waived override", got)
	}
}
func TestSourceRefreshedDiffDoesNotReuseStaleCommandProof(t *testing.T) {
	p := Pack{WorkItemKind: WorkItemTask}
	arts := []Artifact{testArt(ArtifactDiff, "diff", ArtifactInfo, map[string]any{"proof_identity": "B"}), testArt(ArtifactCommand, "cargo test", ArtifactPassed, map[string]any{"proof_identity": "A"})}
	if DeriveStatus(p, arts) != StatusPartial || HasBadge(ComputeBadges(p, arts), BadgeTestsPassed) || ComputeDoneContract(p, arts, DoneContractPolicy{}).Score == 100 {
		t.Fatal("stale evidence certified current tree")
	}
	arts[1].Metadata = map[string]any{"proof_identity": "B"}
	if DeriveStatus(p, arts) != StatusPassed {
		t.Fatal("current test proof rejected")
	}
	for _, meta := range []any{map[string]any{"proof_identity": nil}, map[string]any{}} {
		arts[1].Metadata = meta
		if DeriveStatus(p, arts) != StatusPartial {
			t.Fatal("missing identity certified")
		}
	}
	arts[1].CreatedBy = "root"
	if DeriveStatus(p, arts) != StatusPassed {
		t.Fatal("explicit manual evidence semantics changed")
	}
}
func TestSourcePolicyOnlyStrengthensAndRiskBounded(t *testing.T) {
	p := Pack{WorkItemKind: WorkItemReview}
	a := []Artifact{testArt(ArtifactReview, "review", ArtifactPassed, nil)}
	if DeriveStatusWithPolicy(p, a, DoneContractPolicy{RequireCI: true}) != StatusPartial {
		t.Fatal("missing opted-in CI passed")
	}
	a = append(a, testArt(ArtifactCI, "CI", ArtifactPassed, nil))
	if DeriveStatusWithPolicy(p, a, DoneContractPolicy{RequireCI: true}) != StatusPassed {
		t.Fatal("green CI missing")
	}
	if ComputeRisk(nil) != 0 {
		t.Fatal("empty risk")
	}
	small := []Artifact{testArt(ArtifactDiff, "diff", ArtifactInfo, map[string]any{"additions": 10, "deletions": 0, "risky_files": []any{}})}
	if ComputeRisk(small) != 10 {
		t.Fatal("source untested diff risk")
	}
}
