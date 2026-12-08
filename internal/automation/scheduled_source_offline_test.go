package automation

import (
	"context"
	"otto/internal/orchestrator"
	"path/filepath"
	"strings"
	"testing"
)

func sourceOfflineRunner(t *testing.T, s *ScheduledService, offline bool) {
	t.Helper()
	runner, err := orchestrator.NewRunner(orchestrator.RunnerOptions{
		OfflineE2E: offline, Binary: filepath.Join(t.TempDir(), "must-not-exist"),
		Home: t.TempDir(), Lifecycle: context.Background(),
	})
	must(t, err)
	t.Cleanup(runner.Close)
	s.o.Orchestrator = orchestrator.NewOrchestrator(runner)
}

func TestScheduledSourceOfflineOwnedNonClaudeUsesReportWithoutSession(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	sourceOfflineRunner(t, s, true)
	task := taskFixture(t, o.Tasks)
	// Deliberately absent from the fixture registry: even a RED must not start a CLI.
	task.Provider = "source-offline-unavailable"
	task.CreatedBy = pointer("owner")
	result := s.execute(context.Background(), task, "offline-owned", &scheduledControl{})
	must(t, result.Failure)
	if result.Report == nil || !strings.Contains(*result.Report, "# Processed-ticket follow-up review") || !strings.Contains(*result.Report, "Reviewed: 1") || !strings.Contains(*result.Report, "\n---\n") {
		t.Fatalf("source offline scheduled report missing: %#v", result)
	}
	if result.SessionID != nil || result.Attempts != 1 || result.Canceled {
		t.Fatalf("offline source path must not own a visible session: %#v", result)
	}
	var sessions int
	must(t, o.Tasks.store.Reader.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&sessions))
	if sessions != 0 {
		t.Fatalf("offline run created %d sessions", sessions)
	}
}

func TestScheduledSourceOfflineOwnerlessProviderRestrictionStillAppliesNormally(t *testing.T) {
	for _, offline := range []bool{false, true} {
		t.Run(map[bool]string{false: "normal", true: "isolated"}[offline], func(t *testing.T) {
			s, o := scheduledServiceFixture(t)
			sourceOfflineRunner(t, s, offline)
			task := taskFixture(t, o.Tasks)
			task.Provider = "codex"
			task.CreatedBy = nil
			result := s.execute(context.Background(), task, "offline-ownerless", &scheduledControl{})
			if offline {
				must(t, result.Failure)
				if result.Report == nil || !strings.Contains(*result.Report, "Reviewed: 1") {
					t.Fatalf("isolated source report: %#v", result)
				}
			} else if result.Failure == nil || !strings.Contains(result.Failure.Error(), "require an owning user") || result.Report != nil {
				t.Fatalf("normal ownerless non-claude restriction changed: %#v", result)
			}
			if result.SessionID != nil {
				t.Fatal("ownerless path created a session")
			}
		})
	}
}

func TestScheduledSourceOfflineDoesNotBypassCancellation(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	sourceOfflineRunner(t, s, true)
	task := taskFixture(t, o.Tasks)
	task.Provider = "codex"
	task.CreatedBy = pointer("owner")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result := s.execute(ctx, task, "offline-canceled", &scheduledControl{})
	if !result.Canceled || result.Failure != context.Canceled || result.Report != nil || result.SessionID != nil {
		t.Fatalf("offline run bypassed cancellation: %#v", result)
	}
}
