package proof

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestSourceEnumRoundtrips(t *testing.T) {
	roundtrip := func(raw string, target any) {
		t.Helper()
		quoted := strconv.Quote(raw)
		if e := json.Unmarshal([]byte(quoted), target); e != nil {
			t.Fatal(raw, e)
		}
		back, e := json.Marshal(target)
		if e != nil || string(back) != quoted {
			t.Fatal(raw, string(back), e)
		}
	}
	for _, raw := range []string{"missing", "partial", "passed", "failed", "waived"} {
		var target ProofStatus
		roundtrip(raw, &target)
	}
	for _, raw := range []string{"command", "log", "screenshot", "video", "diff", "ci", "api", "db", "kafka", "review", "approval", "pr_check", "self_review"} {
		var target ArtifactKind
		roundtrip(raw, &target)
	}
	for _, raw := range []string{"passed", "failed", "pending", "info"} {
		var target ArtifactStatus
		roundtrip(raw, &target)
	}
	for _, raw := range []string{"session", "goal_loop", "review", "workflow_run", "task", "manual"} {
		var target WorkItemKind
		roundtrip(raw, &target)
	}
}
func TestSourceLooksLikeTestCommandPositiveAndNegative(t *testing.T) {
	for _, command := range []string{"cargo test --workspace", "npm test", "go test ./...", "npx playwright test"} {
		if !LooksLikeTestCommand(command) {
			t.Fatal(command)
		}
	}
	for _, command := range []string{"true", "echo done", "ls -la"} {
		if LooksLikeTestCommand(command) {
			t.Fatal(command)
		}
	}
}
func TestSourceRiskClampsAndAllBadgeStates(t *testing.T) {
	big := []Artifact{testArt(ArtifactDiff, "diff", ArtifactInfo, map[string]any{"additions": 100000, "deletions": 100000, "risky_files": []any{"a/migrations/0077.sql", "b/auth.rs", "c/policy.rs", "d/Cargo.lock"}}), testArt(ArtifactReview, "review", ArtifactFailed, nil)}
	if ComputeRisk(big) != 100 {
		t.Fatal("source risk clamp", ComputeRisk(big))
	}
	p := Pack{WorkItemKind: WorkItemSession}
	if !HasBadge(ComputeBadges(p, nil), BadgeNoProof) {
		t.Fatal("no proof badge")
	}
	full := []Artifact{testArt(ArtifactDiff, "diff", ArtifactInfo, map[string]any{"risky_files": []any{}}), testArt(ArtifactCommand, "cargo test", ArtifactPassed, nil)}
	pp := p
	pp.Status = StatusPassed
	b := ComputeBadges(pp, full)
	if !HasBadge(b, BadgeTestsPassed) || !HasBadge(b, BadgeCiMissing) {
		t.Fatal(b)
	}
	for _, tc := range []struct {
		kind   ArtifactKind
		status ArtifactStatus
		title  string
		badge  Badge
		want   bool
	}{
		{ArtifactCommand, ArtifactFailed, "cargo test", BadgeTestsFailed, true},
		{ArtifactApproval, ArtifactPassed, "a", BadgeHumanApproved, true},
		{ArtifactDB, ArtifactInfo, "q", BadgeDbApiVerified, false},
		{ArtifactDB, ArtifactPassed, "q", BadgeDbApiVerified, true},
		{ArtifactReview, ArtifactFailed, "r", BadgeReviewUnresolved, true},
		{ArtifactCI, ArtifactPassed, "CI", BadgeCiPassed, true},
		{ArtifactCI, ArtifactFailed, "CI", BadgeCiFailed, true},
		{ArtifactCI, ArtifactPending, "CI", BadgeCiPending, true},
		{ArtifactScreenshot, ArtifactInfo, "shot", BadgeUiVerified, true},
		{ArtifactVideo, ArtifactInfo, "clip", BadgeUiVerified, true},
		{ArtifactKafka, ArtifactPassed, "topic", BadgeDbApiVerified, true},
		{ArtifactPRCheck, ArtifactFailed, "pr", BadgePrInconsistent, true},
	} {
		a := []Artifact{testArt(tc.kind, tc.title, tc.status, nil)}
		if HasBadge(ComputeBadges(p, a), tc.badge) != tc.want {
			t.Fatal(tc)
		}
	}
	risky := []Artifact{testArt(ArtifactDiff, "d", ArtifactInfo, map[string]any{"risky_files": []any{"a/migrations/x.sql"}})}
	if !HasBadge(ComputeBadges(p, risky), BadgeRiskyChange) {
		t.Fatal("risky file badge")
	}
	p.Status = StatusWaived
	p.WaivedBy = stringPtr("u")
	if !HasBadge(ComputeBadges(p, nil), BadgeWaived) {
		t.Fatal("waived badge")
	}
}
func TestSourceDefaultPolicyEqualsLegacyAcrossEveryKindAndFixture(t *testing.T) {
	fixtures := [][]Artifact{nil, {testArt(ArtifactDiff, "diff", ArtifactInfo, nil)}, {testArt(ArtifactDiff, "diff", ArtifactInfo, nil), testArt(ArtifactCommand, "cargo test", ArtifactPassed, nil)}, {testArt(ArtifactCommand, "cargo test", ArtifactFailed, nil)}, {testArt(ArtifactReview, "rev", ArtifactPassed, nil)}, {testArt(ArtifactReview, "rev", ArtifactFailed, nil)}, {testArt(ArtifactLog, "node", ArtifactPassed, nil), testArt(ArtifactApproval, "ap", ArtifactPending, nil)}}
	for _, kind := range []WorkItemKind{WorkItemSession, WorkItemGoalLoop, WorkItemTask, WorkItemReview, WorkItemWorkflowRun, WorkItemManual} {
		p := Pack{WorkItemKind: kind}
		for _, arts := range fixtures {
			if DeriveStatusWithPolicy(p, arts, DoneContractPolicy{}) != DeriveStatus(p, arts) {
				t.Fatal("default changed legacy", kind)
			}
		}
	}
	p := Pack{WorkItemKind: WorkItemSession}
	policy := DoneContractPolicy{}.WithRepo(RepoProofConfig{RequireTest: true, RequireCI: true})
	if DeriveStatusWithPolicy(p, []Artifact{testArt(ArtifactCommand, "cargo test", ArtifactFailed, nil)}, policy) != StatusFailed || DeriveStatusWithPolicy(p, nil, policy) != StatusMissing {
		t.Fatal("repo policy relaxed failed/missing")
	}
	full := []Artifact{testArt(ArtifactDiff, "diff", ArtifactInfo, nil), testArt(ArtifactCommand, "cargo test", ArtifactPassed, nil)}
	if DeriveStatus(p, full) != StatusPassed || DeriveStatusWithPolicy(p, full, policy) != StatusPartial {
		t.Fatal("missing CI not enforced")
	}
	full = append(full, testArt(ArtifactCI, "CI", ArtifactPassed, nil))
	if DeriveStatusWithPolicy(p, full, policy) != StatusPassed {
		t.Fatal("green CI not admitted")
	}
}
func TestSourceDoneContractScoresAndRequiredItems(t *testing.T) {
	p := Pack{WorkItemKind: WorkItemSession}
	base := ComputeDoneContract(p, nil, DoneContractPolicy{})
	if base.Score != 0 || base.Required < 3 {
		t.Fatal(base)
	}
	full := []Artifact{testArt(ArtifactDiff, "diff", ArtifactInfo, nil), testArt(ArtifactCommand, "cargo test", ArtifactPassed, nil)}
	if c := ComputeDoneContract(p, full, DoneContractPolicy{}); c.Score != 100 {
		t.Fatal(c)
	}
	if c := ComputeDoneContract(p, full[:1], DoneContractPolicy{}); c.Score != 58 {
		t.Fatal(c)
	}
	p.WaivedBy = stringPtr("u")
	if c := ComputeDoneContract(p, nil, DoneContractPolicy{}); c.Score != 100 {
		t.Fatal(c)
	}
	manual := Pack{WorkItemKind: WorkItemManual}
	loose := ComputeDoneContract(manual, nil, DoneContractPolicy{})
	strict := ComputeDoneContract(manual, nil, DoneContractPolicy{}.WithRepo(RepoProofConfig{RequireCI: true, RequireTest: true}))
	if strict.Required <= loose.Required {
		t.Fatal("opt-ins did not add required items")
	}
	short, truncated := Preview("hello")
	if short != "hello" || truncated {
		t.Fatal(short, truncated)
	}
	long, truncated := Preview(strings.Repeat("x", PreviewCap+100))
	if !truncated || len(long) > PreviewCap+4 {
		t.Fatal("source preview cap")
	}
}
