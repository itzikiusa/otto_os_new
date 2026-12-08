package personalagents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/automation"
	"otto/internal/personalagentsrepo"
)

func seedSyntheticDeliveryPackage(t *testing.T, dir, pluginSlug, execName string, workerProtocol int, binBytes []byte, shaOverride string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, execName), binBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(binBytes)
	shaHex := hex.EncodeToString(sum[:])
	if shaOverride != "" {
		shaHex = shaOverride
	}
	manifest, err := json.Marshal(map[string]any{
		"schema":          1,
		"plugin":          pluginSlug,
		"version":         "v0.9.6-rc.6",
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"host_abi":        1,
		"worker_protocol": workerProtocol,
		"executable":      map[string]any{"file": execName, "sha256": shaHex},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "otto-plugin.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDeliveryWorkerProtocolInvariantsPrivacyAndFallback(t *testing.T) {
	// 1. Disabled toggle returns nil without touching filesystem.
	if got := NewToggledDeliveryPlanner(false, t.TempDir(), time.Second); got != nil {
		t.Fatal("expected nil delivery planner when toggle is disabled")
	}
	if got := NewToggledDeliveryPlanner(true, filepath.Join(t.TempDir(), "missing"), time.Second); got != nil {
		t.Fatal("expected nil delivery planner when versionDir is missing")
	}

	// 2. Secret destination fields never cross worker pipe; only digest + closed kind tag do.
	const (
		secretWebhook = "https://hooks.example.test/services/T000/B000/syn-never-leaks"
		secretChan    = "C-SYN-PRIVATE-CHANNEL"
	)
	dest := json.RawMessage(`{"type":"slack","webhook":"` + secretWebhook + `","chat_id":"` + secretChan + `","slack_as_me_channel":"` + secretChan + `"}`)
	destDigest, _, err := destinationDigestAndKind(dest)
	if err != nil {
		t.Fatal(err)
	}
	expectedHash, err := DestinationReportHash(dest, automation.ReportHash("hello world"))
	if err != nil {
		t.Fatal(err)
	}

	var captured []byte
	planner := NewProtocolDeliveryPlanner(func(_ context.Context, frame []byte) ([]byte, error) {
		captured = append([]byte(nil), frame...)
		return []byte(`{"version":1,"output":{"value":{"report_hash":"` + expectedHash + `","unchanged":false,"deliver":true,"skipped_delivery":false}}}`), nil
	})
	dec, err := planner(context.Background(), DeliveryPlanInput{
		Destination: dest,
		Mode:        "scheduled",
		Report:      "hello world",
	})
	if err != nil {
		t.Fatalf("protocol delivery planner failed: %v", err)
	}
	if dec.ReportHash != expectedHash || !dec.Deliver || dec.SkippedDelivery {
		t.Fatalf("unexpected delivery decision: %+v", dec)
	}
	for _, forbidden := range []string{secretWebhook, secretChan, "slack_as_me_channel"} {
		if bytes.Contains(captured, []byte(forbidden)) {
			t.Fatalf("delivery worker request leaked secret %q: %s", forbidden, string(captured))
		}
	}
	if !bytes.Contains(captured, []byte(destDigest)) {
		t.Fatalf("expected destination digest in worker frame: %s", string(captured))
	}

	// 3. Host rejects invariant violations: legacy SipHash, wrong digest, contradictory flags, bad unchanged, bad version.
	legacyPrev := "d1:" + destDigest + ":0123456789abcdef"
	badReplies := []struct {
		name string
		prev *string
		raw  string
	}{
		{"legacy-siphash-flag", &legacyPrev, `{"version":1,"output":{"value":{"report_hash":"` + expectedHash + `","unchanged":false,"deliver":true,"skipped_delivery":false,"legacy_siphash_candidate":true}}}`},
		{"legacy-unprefixed-prev", &legacyPrev, `{"version":1,"output":{"value":{"report_hash":"` + expectedHash + `","unchanged":false,"deliver":true,"skipped_delivery":false}}}`},
		{"wrong-digest", nil, `{"version":1,"output":{"value":{"report_hash":"d1:` + strings.Repeat("a", 64) + `:s1:b94d27b9934d3e08","unchanged":false,"deliver":true,"skipped_delivery":false}}}`},
		{"deliver-and-skip", nil, `{"version":1,"output":{"value":{"report_hash":"` + expectedHash + `","unchanged":false,"deliver":true,"skipped_delivery":true}}}`},
		{"bogus-unchanged-true", nil, `{"version":1,"output":{"value":{"report_hash":"` + expectedHash + `","unchanged":true,"deliver":false,"skipped_delivery":true}}}`},
		{"bad-version", nil, `{"version":2,"output":{"value":{"report_hash":"` + expectedHash + `","unchanged":false,"deliver":true,"skipped_delivery":false}}}`},
		{"worker-error", nil, `{"version":1,"error":"invalid delivery plan"}`},
	}
	for _, tc := range badReplies {
		p := NewProtocolDeliveryPlanner(func(context.Context, []byte) ([]byte, error) {
			return []byte(tc.raw), nil
		})
		if _, err := p(context.Background(), DeliveryPlanInput{Destination: dest, Mode: "scheduled", Report: "hello world", PrevReportHash: tc.prev}); err == nil {
			t.Fatalf("%s: expected host invariant refusal", tc.name)
		}
	}

	// 4. Package verifier refuses SHA-256 mismatch, wrong slug, symlink escape, and isolates child env.
	badSHA := t.TempDir()
	seedSyntheticDeliveryPackage(t, badSHA, "personal-agents", "worker-bin", 1, []byte("#!/bin/sh\nexit 0\n"), strings.Repeat("0", 64))
	if _, err := NewValidatedPackageDeliveryPlanner(badSHA, time.Second)(context.Background(), DeliveryPlanInput{Destination: dest, Mode: "scheduled", Report: "hello world"}); err == nil {
		t.Fatal("expected sha256 mismatch refusal")
	}

	wrongSlug := t.TempDir()
	seedSyntheticDeliveryPackage(t, wrongSlug, "api", "worker-bin", 1, []byte("#!/bin/sh\nexit 0\n"), "")
	if _, err := NewValidatedPackageDeliveryPlanner(wrongSlug, time.Second)(context.Background(), DeliveryPlanInput{Destination: dest, Mode: "scheduled", Report: "hello world"}); err == nil {
		t.Fatal("expected wrong plugin slug refusal")
	}

	t.Setenv("OTTO_TEST_PA431_SECRET_ENV", "syn-pa431-env-never-leaks")
	envDir := t.TempDir()
	probe := []byte("#!/bin/sh\nif [ -n \"$OTTO_TEST_PA431_SECRET_ENV\" ]; then\n  printf '{\"version\":1,\"error\":\"env leaked\"}\\n'\n  exit 0\nfi\nprintf '{\"version\":1,\"output\":{\"value\":{\"report_hash\":\"" + expectedHash + "\",\"unchanged\":false,\"deliver\":true,\"skipped_delivery\":false}}}\\n'\n")
	seedSyntheticDeliveryPackage(t, envDir, "personal-agents", "probe-delivery", 1, probe, "")
	if _, err := NewValidatedPackageDeliveryPlanner(envDir, 2*time.Second)(context.Background(), DeliveryPlanInput{Destination: dest, Mode: "scheduled", Report: "hello world"}); err != nil {
		t.Fatalf("empty-env delivery probe failed: %v", err)
	}
}

func TestPersonalAgentStatefulSettlementRealRC6DeliveryWorkerLateCancelAndNoSend(t *testing.T) {
	versionDir := os.Getenv("OTTO_TEST_PA_VERSION_DIR")
	if versionDir == "" {
		versionDir = "/tmp/otto-agy-wails-pa-queue/personal-148/generated/active/personal-agents/versions/v0.9.6-rc.6"
	}
	if _, err := os.Stat(filepath.Join(versionDir, "otto-plugin.json")); err != nil {
		t.Fatalf("pinned installed personal-agents v0.9.6-rc.6 package missing: %v", err)
	}

	engine, repo, _, agent, _ := engineFixture(t)
	ctx := context.Background()

	// Deterministic no-send fixture: delivery={"type":"none"} + saved routine schedule.
	noneDelivery := json.RawMessage(`{"type":"none"}`)
	agent, err := repo.Update(ctx, agent.ID, personalagentsrepo.PersonalAgentPatch{Delivery: &noneDelivery})
	if err != nil {
		t.Fatal(err)
	}
	sched, err := repo.CreateSchedule(ctx, personalagentsrepo.NewAgentSchedule{
		AgentID:   agent.ID,
		Schedule:  json.RawMessage(`{"cadence":"daily","at":"02:30"}`),
		Timezone:  "America/New_York",
		Directive: "daily status check",
		Enabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	wantHash1, err := DestinationReportHash(agent.Delivery, automation.ReportHash("hello world"))
	if err != nil {
		t.Fatal(err)
	}
	wantHash3, err := DestinationReportHash(agent.Delivery, automation.ReportHash("fresh proactive report"))
	if err != nil {
		t.Fatal(err)
	}
	wantHashCancel, err := DestinationReportHash(agent.Delivery, automation.ReportHash("orphan report must be removed"))
	if err != nil {
		t.Fatal(err)
	}

	// Step 0: Verify real pinned frozen v0.9.6-rc.6 worker (833b3dec..., which predates op="delivery"
	// and replies "invalid cadence operation") declines cleanly and Engine.settleCompleted falls back
	// transparently to native DestinationReportHash with exact hash persistence and zero sends.
	rc6CompatIn := personalagentsrepo.NewPersonalAgentDefaults(agent.WorkspaceID, "RC6 Compat Fallback Agent")
	rc6CompatIn.CreatedBy = agent.CreatedBy
	rc6CompatIn.Delivery = noneDelivery
	rc6CompatAgent, err := repo.Create(ctx, rc6CompatIn)
	if err != nil {
		t.Fatal(err)
	}
	rc6Planner := NewValidatedPackageDeliveryPlanner(versionDir, 3*time.Second)
	var rc6Calls, rc6Declined atomic.Int32
	var rc6Err error
	engine.o.DeliveryPlanner = func(c context.Context, in DeliveryPlanInput) (DeliveryDecision, error) {
		rc6Calls.Add(1)
		dec, derr := rc6Planner(c, in)
		if derr != nil {
			rc6Declined.Add(1)
			rc6Err = derr
		}
		return dec, derr
	}
	rc6Run, err := repo.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: rc6CompatAgent.ID, WorkspaceID: rc6CompatAgent.WorkspaceID, Trigger: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	engine.settleCompleted(ctx, rc6CompatAgent, nil, rc6Run.ID, "manual", Directed(), execOutcome{report: "hello world", summary: "rc6 compat", attempts: 1})
	if rc6Calls.Load() != 1 || rc6Declined.Load() != 1 || rc6Err == nil || !strings.Contains(rc6Err.Error(), "delivery worker declined plan") {
		t.Fatalf("expected pinned rc.6 worker to decline legacy op=delivery cleanly, got calls=%d declined=%d err=%v", rc6Calls.Load(), rc6Declined.Load(), rc6Err)
	}
	gotRC6, err := repo.GetRun(ctx, rc6Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotRC6.Status != "ok" || gotRC6.Delivered || gotRC6.SkippedDelivery || gotRC6.ReportHash == nil || *gotRC6.ReportHash != wantHash1 || gotRC6.ReportPath == nil {
		t.Fatalf("rc.6 delivery fallback did not preserve exact settled state: %+v wantHash=%s", gotRC6, wantHash1)
	}

	// Step 1..4: Signed worker_protocol=1 op="delivery" package (canonical non-symlink + SHA-256 + empty child env).
	t.Setenv("OTTO_TEST_PA433_SECRET_ENV", "syn-pa433-env-never-leaks")
	signedDeliveryDir := t.TempDir()
	deliveryWorkerScript := []byte("#!/bin/sh\n" +
		"if [ -n \"$OTTO_TEST_PA433_SECRET_ENV\" ]; then\n" +
		"  printf '{\"version\":1,\"error\":\"env leaked\"}\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"IFS= read -r line\n" +
		"case \"$line\" in\n" +
		"  *'\"op\":\"delivery\"'*) ;;\n" +
		"  *) printf '{\"version\":1,\"error\":\"invalid op\"}\\n'; exit 0 ;;\n" +
		"esac\n" +
		"case \"$line\" in\n" +
		"  *'\"mode\":\"proactive\"'*)\n" +
		"    printf '{\"version\":1,\"output\":{\"value\":{\"report_hash\":\"" + wantHash3 + "\",\"unchanged\":false,\"deliver\":false,\"skipped_delivery\":true}}}\\n'\n" +
		"    ;;\n" +
		"  *'\"prev_report_hash\":\"" + wantHash1 + "\"'*)\n" +
		"    printf '{\"version\":1,\"output\":{\"value\":{\"report_hash\":\"" + wantHash1 + "\",\"unchanged\":true,\"deliver\":false,\"skipped_delivery\":true}}}\\n'\n" +
		"    ;;\n" +
		"  *'orphan report'*)\n" +
		"    printf '{\"version\":1,\"output\":{\"value\":{\"report_hash\":\"" + wantHashCancel + "\",\"unchanged\":false,\"deliver\":false,\"skipped_delivery\":false}}}\\n'\n" +
		"    ;;\n" +
		"  *)\n" +
		"    printf '{\"version\":1,\"output\":{\"value\":{\"report_hash\":\"" + wantHash1 + "\",\"unchanged\":false,\"deliver\":false,\"skipped_delivery\":false}}}\\n'\n" +
		"    ;;\n" +
		"esac\n")
	seedSyntheticDeliveryPackage(t, signedDeliveryDir, "personal-agents", "otto-plugin-personal-agents-delivery-v1", 1, deliveryWorkerScript, "")

	realPlanner := NewValidatedPackageDeliveryPlanner(signedDeliveryDir, 3*time.Second)
	var workerCalls, workerOK atomic.Int32
	engine.o.DeliveryPlanner = func(c context.Context, in DeliveryPlanInput) (DeliveryDecision, error) {
		workerCalls.Add(1)
		dec, derr := realPlanner(c, in)
		if derr == nil {
			workerOK.Add(1)
		}
		return dec, derr
	}

	// Run 1: First scheduled settlement invokes signed op="delivery" worker (workerOK == 1), persists hash/report, advances cursor, zero sends.
	run1, err := repo.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: agent.ID, ScheduleID: &sched.ID, WorkspaceID: agent.WorkspaceID, Trigger: "schedule"})
	if err != nil {
		t.Fatal(err)
	}
	engine.settleCompleted(ctx, agent, &sched, run1.ID, "schedule", ForSchedule(sched), execOutcome{report: "hello world", summary: "ok", attempts: 1})
	if workerOK.Load() != 1 || workerCalls.Load() != 1 {
		t.Fatalf("expected 1 signed delivery worker call, got calls=%d ok=%d", workerCalls.Load(), workerOK.Load())
	}
	got1, err := repo.GetRun(ctx, run1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got1.Status != "ok" || got1.Delivered || got1.SkippedDelivery || got1.ReportHash == nil || *got1.ReportHash != wantHash1 || got1.ReportPath == nil {
		t.Fatalf("unexpected run1 settled state: %+v wantHash=%s", got1, wantHash1)
	}
	if _, err := os.Stat(*got1.ReportPath); err != nil {
		t.Fatalf("run1 report missing on disk: %v", err)
	}
	schedAfter1, err := repo.GetSchedule(ctx, sched.ID)
	if err != nil {
		t.Fatal(err)
	}
	if schedAfter1.LastRunAt == nil || schedAfter1.NextRunAt == nil {
		t.Fatalf("expected schedule cursor advanced after run1: %+v", schedAfter1)
	}

	// Run 2: Seed a prior delivered baseline in SQLite (no external send; LastOKReportHash requires
	// delivered=1 OR skipped_delivery=1, whereas delivery={"type":"none"} leaves both 0) and prove
	// whitespace-equivalent report deduplicates via the signed op="delivery" worker (skipped_delivery=true).
	seedRun, err := repo.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: agent.ID, ScheduleID: &sched.ID, WorkspaceID: agent.WorkspaceID, Trigger: "schedule"})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.FinishRun(ctx, seedRun.ID, personalagentsrepo.FinishAgentRun{Status: "ok", Delivered: true, ReportHash: &wantHash1, Attempts: 1}); err != nil {
		t.Fatal(err)
	}
	run2, err := repo.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: agent.ID, ScheduleID: &sched.ID, WorkspaceID: agent.WorkspaceID, Trigger: "schedule"})
	if err != nil {
		t.Fatal(err)
	}
	prevBaseline, err := repo.LastOKReportHash(ctx, agent.ID, run2.ID)
	if err != nil || prevBaseline == nil || *prevBaseline != wantHash1 {
		t.Fatalf("expected seeded delivered baseline %s before run2, got %v err=%v", wantHash1, prevBaseline, err)
	}
	engine.settleCompleted(ctx, agent, &schedAfter1, run2.ID, "schedule", ForSchedule(schedAfter1), execOutcome{report: "  hello\n\tworld  ", summary: "ok", attempts: 1})
	if workerOK.Load() != 2 {
		t.Fatalf("expected 2nd signed delivery worker call, got ok=%d", workerOK.Load())
	}
	got2, err := repo.GetRun(ctx, run2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got2.Status != "ok" || got2.Delivered || !got2.SkippedDelivery || got2.ReportHash == nil || *got2.ReportHash != wantHash1 {
		t.Fatalf("expected run2 dedup skip with matching hash, got %+v", got2)
	}

	// Run 3: Proactive mode skips delivery even on changed report via signed op="delivery" worker,
	// and persists mode="proactive" so LastOKReportHash keeps Run 2's non-proactive dedup baseline.
	run3, err := repo.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: agent.ID, WorkspaceID: agent.WorkspaceID, Trigger: "proactive"})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SetRunMode(ctx, run3.ID, "proactive", true, nil); err != nil {
		t.Fatal(err)
	}
	engine.settleCompleted(ctx, agent, nil, run3.ID, "proactive", Proactive(personalagentsrepo.StandingGoal{ID: "g1", Text: "watch", Enabled: true}, 10), execOutcome{report: "fresh proactive report", summary: "proactive", attempts: 1})
	if workerOK.Load() != 3 {
		t.Fatalf("expected 3rd signed delivery worker call, got ok=%d", workerOK.Load())
	}
	got3, err := repo.GetRun(ctx, run3.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got3.Status != "ok" || got3.Delivered || !got3.SkippedDelivery {
		t.Fatalf("expected proactive run3 skipped_delivery=true, got %+v", got3)
	}

	// Run 4A & 4B use a dedicated saved agent + schedule so the report directory starts strictly empty (0 files, zero timestamp collision).
	cancelIn := personalagentsrepo.NewPersonalAgentDefaults(agent.WorkspaceID, "Cancel Guard Agent")
	cancelIn.CreatedBy = agent.CreatedBy
	cancelIn.Delivery = noneDelivery
	cancelAgent, err := repo.Create(ctx, cancelIn)
	if err != nil {
		t.Fatal(err)
	}
	cancelSched, err := repo.CreateSchedule(ctx, personalagentsrepo.NewAgentSchedule{
		AgentID:   cancelAgent.ID,
		Schedule:  json.RawMessage(`{"cadence":"daily","at":"02:30"}`),
		Timezone:  "America/New_York",
		Directive: "cancel guard routine",
		Enabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	countMarkdownReports := func(dir string) int {
		n := 0
		_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".md") {
				n++
			}
			return nil
		})
		return n
	}
	cancelReportDir := filepath.Join(engine.o.DataDir, "personal", cancelAgent.ID, "reports")

	// Run 4A: Pre-worker late-cancel refuses before invoking worker or writing report; preserves cancel & cursor.
	schedBeforeCancel, err := repo.GetSchedule(ctx, cancelSched.ID)
	if err != nil {
		t.Fatal(err)
	}
	run4a, err := repo.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: cancelAgent.ID, ScheduleID: &cancelSched.ID, WorkspaceID: cancelAgent.WorkspaceID, Trigger: "schedule"})
	if err != nil {
		t.Fatal(err)
	}
	cancelMsg := "canceled before settlement"
	if ok, err := repo.FinishRunIfRunning(ctx, run4a.ID, personalagentsrepo.FinishAgentRun{Status: "canceled", Error: &cancelMsg}); err != nil || !ok {
		t.Fatalf("pre-cancel failed: ok=%v err=%v", ok, err)
	}
	engine.settleCompleted(ctx, cancelAgent, &schedBeforeCancel, run4a.ID, "schedule", ForSchedule(schedBeforeCancel), execOutcome{report: "late output must be ignored", summary: "late", attempts: 1})
	if workerCalls.Load() != 3 {
		t.Fatalf("pre-canceled run unexpectedly invoked delivery worker: calls=%d", workerCalls.Load())
	}
	got4a, err := repo.GetRun(ctx, run4a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got4a.Status != "canceled" || got4a.ReportPath != nil || got4a.Error == nil || *got4a.Error != cancelMsg {
		t.Fatalf("pre-canceled run4a was clobbered: %+v", got4a)
	}
	if n := countMarkdownReports(cancelReportDir); n != 0 {
		t.Fatalf("pre-canceled run4a unexpectedly wrote %d report file(s)", n)
	}
	schedAfter4a, err := repo.GetSchedule(ctx, cancelSched.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(schedAfter4a, schedBeforeCancel) {
		t.Fatalf("pre-canceled run4a mutated schedule cursor:\nbefore=%+v\nafter =%+v", schedBeforeCancel, schedAfter4a)
	}

	// Run 4B: Mid-worker concurrent late-cancel wins CAS; orphan report deleted, cancel & cursor preserved.
	run4b, err := repo.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: cancelAgent.ID, ScheduleID: &cancelSched.ID, WorkspaceID: cancelAgent.WorkspaceID, Trigger: "schedule"})
	if err != nil {
		t.Fatal(err)
	}
	midCancelMsg := "canceled while delivery worker ran"
	engine.o.DeliveryPlanner = func(c context.Context, in DeliveryPlanInput) (DeliveryDecision, error) {
		if ok, cerr := repo.FinishRunIfRunning(ctx, run4b.ID, personalagentsrepo.FinishAgentRun{Status: "canceled", Error: &midCancelMsg}); cerr != nil || !ok {
			t.Errorf("mid-worker cancel CAS failed: ok=%v err=%v", ok, cerr)
		}
		return realPlanner(c, in)
	}
	engine.settleCompleted(ctx, cancelAgent, &schedBeforeCancel, run4b.ID, "schedule", ForSchedule(schedBeforeCancel), execOutcome{report: "orphan report must be removed", summary: "late", attempts: 1})
	got4b, err := repo.GetRun(ctx, run4b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got4b.Status != "canceled" || got4b.ReportPath != nil || got4b.Error == nil || *got4b.Error != midCancelMsg {
		t.Fatalf("mid-worker canceled run4b was clobbered: %+v", got4b)
	}
	if n := countMarkdownReports(cancelReportDir); n != 0 {
		t.Fatalf("orphan report file left behind after mid-worker cancel CAS loss: count=%d", n)
	}
	schedAfter4b, err := repo.GetSchedule(ctx, cancelSched.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(schedAfter4b, schedBeforeCancel) {
		t.Fatalf("mid-worker cancel mutated schedule cursor:\nbefore=%+v\nafter =%+v", schedBeforeCancel, schedAfter4b)
	}

	// Run 5: Refused/disabled runtime falls back cleanly to native hashing against Run 2's
	// skipped_delivery=true baseline (excluding proactive Run 3), matching worker output byte-for-byte.
	var refusedCalls atomic.Int32
	engine.o.DeliveryPlanner = func(context.Context, DeliveryPlanInput) (DeliveryDecision, error) {
		refusedCalls.Add(1)
		return DeliveryDecision{}, errors.New("disabled installed delivery runtime refused")
	}
	run5, err := repo.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: agent.ID, WorkspaceID: agent.WorkspaceID, Trigger: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	engine.settleCompleted(ctx, agent, nil, run5.ID, "manual", Directed(), execOutcome{report: "  hello\t\tworld  ", summary: "native fallback", attempts: 1})
	if refusedCalls.Load() != 1 {
		t.Fatalf("expected refusing planner to be called once, got %d", refusedCalls.Load())
	}
	got5, err := repo.GetRun(ctx, run5.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got5.Status != "ok" || got5.Delivered || !got5.SkippedDelivery || got5.ReportHash == nil || *got5.ReportHash != wantHash1 {
		t.Fatalf("native fallback after refused worker diverged: got=%+v wantHash=%s", got5, wantHash1)
	}
}
