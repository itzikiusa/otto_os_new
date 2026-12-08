//go:build !otto_git_plugin_only

package proof

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"otto/internal/events"
	"otto/internal/gitservice"
)

func TestSourcePRGateStoredStatusOverrideAuditAndEvent(t *testing.T) {
	t.Setenv("OTTO_PROOF_REQUIRE_PR", "1")
	s, db, bus := proofFixture(t)
	ctx := context.Background()
	p, err := s.Gate(ctx, WorkItemTask, "pr", "pack-workspace", "PR", "u")
	if err != nil {
		t.Fatal(err)
	}
	req := gitservice.CreatePrRequest{ProofPackID: &p.ID}
	// The source ignores the supplied workspace and uses the persisted status.
	for _, status := range []ProofStatus{StatusMissing, StatusPartial, StatusFailed, StatusPassed, StatusWaived} {
		if _, err := db.Writer.ExecContext(ctx, "UPDATE proof_packs SET status=? WHERE id=?", status, p.ID); err != nil {
			t.Fatal(err)
		}
		err := s.CheckPRAllowed(ctx, "different-workspace", req)
		if PRShouldBlock(status, false) {
			want := fmt.Sprintf("proof pack %s is '%s', not passed — provide evidence or open with allow_unproven to override", p.ID, status)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatal(status, err)
			}
		} else if err != nil {
			t.Fatal(status, err)
		}
		arts, err := s.repo.ListArtifacts(ctx, p.ID)
		if err != nil || len(arts) != 0 {
			t.Fatal("non-override gate mutated evidence", arts, err)
		}
	}
	if _, err := db.Writer.ExecContext(ctx, "UPDATE proof_packs SET status='failed' WHERE id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	sub := bus.Subscribe()
	defer sub.Close()
	yes := true
	req.AllowUnproven = &yes
	if err := s.CheckPRAllowed(ctx, "different-workspace", req); err != nil {
		t.Fatal(err)
	}
	arts, err := s.repo.ListArtifacts(ctx, p.ID)
	if err != nil || len(arts) != 1 {
		t.Fatal(arts, err)
	}
	a := arts[0]
	if a.Kind != ArtifactApproval || a.Title != "PR opened over unproven proof" || a.Status != ArtifactPassed || a.CreatedBy != "otto" || a.ContentRef == nil || *a.ContentRef != "A pull request was opened despite an unproven proof pack (explicit override)." {
		t.Fatal(a)
	}
	if v, _ := meta(a, "override"); v != true {
		t.Fatal(a.Metadata)
	}
	if v, _ := metaString(a, "kind"); v != "pr_override" {
		t.Fatal(a.Metadata)
	}
	event, err := sub.TryRecv()
	if _, ok := event.(events.ProofPackUpdated); err != nil || !ok {
		t.Fatal(event, err)
	}
}

func TestSourcePRGateUnknownReadFailureAndExactEnvironment(t *testing.T) {
	s, db, _ := proofFixture(t)
	ctx := context.Background()
	p, err := s.Gate(ctx, WorkItemTask, "env", "ws", "PR", "u")
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"0", "false", "FALSE", "False", "", " false", "false ", "falſe", "00", "1"} {
		t.Setenv("OTTO_PROOF_REQUIRE_PR", value)
		err := s.CheckPRAllowed(ctx, "ws", gitservice.CreatePrRequest{ProofPackID: &p.ID})
		allowed := value == "0" || (len(value) == 5 && strings.EqualFold(value, "false"))
		if (err == nil) != allowed {
			t.Fatal(value, err)
		}
	}
	t.Setenv("OTTO_PROOF_REQUIRE_PR", "1")
	unknown := "unknown"
	if err := s.CheckPRAllowed(ctx, "ws", gitservice.CreatePrRequest{ProofPackID: &unknown}); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckPRAllowed(ctx, "ws", gitservice.CreatePrRequest{}); err != nil {
		t.Fatal(err)
	}
	// Failed reads are deliberately best effort in the source gate.
	db.Close()
	if err := s.CheckPRAllowed(ctx, "ws", gitservice.CreatePrRequest{ProofPackID: &p.ID}); err != nil {
		t.Fatal(err)
	}
	if err := s.AfterPRCreated(ctx, gitservice.Repo{}, 1, gitservice.CreatePrRequest{ProofPackID: &p.ID}, gitservice.NoCIStatus()); err != nil {
		t.Fatal(err)
	}
}
