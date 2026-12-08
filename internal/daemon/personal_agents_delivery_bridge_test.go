package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"otto/internal/automation"
	"otto/internal/personalagents"
)

func TestResolveInstalledPersonalAgentsDeliveryPlannerToggleAndHostWiring(t *testing.T) {
	root := t.TempDir()
	lookupUnset := func(string) (string, bool) { return "", false }
	lookupOff := func(k string) (string, bool) {
		if k == envPersonalAgentsDeliveryWorker {
			return "0", true
		}
		return "", false
	}
	lookupOn := func(k string) (string, bool) {
		if k == envPersonalAgentsDeliveryWorker {
			return "1", true
		}
		return "", false
	}

	// 1. Default unset and explicit "0" return nil without touching filesystem.
	if p := resolveInstalledPersonalAgentsDeliveryPlanner(root, lookupUnset, time.Second); p != nil {
		t.Fatal("expected nil delivery planner when OTTO_ENABLE_PERSONAL_AGENTS_DELIVERY is unset")
	}
	if p := resolveInstalledPersonalAgentsDeliveryPlanner(root, lookupOff, time.Second); p != nil {
		t.Fatal("expected nil delivery planner when OTTO_ENABLE_PERSONAL_AGENTS_DELIVERY=0")
	}

	// 2. Enabled toggle with missing active package declines cleanly to nil.
	if p := resolveInstalledPersonalAgentsDeliveryPlanner(root, lookupOn, time.Second); p != nil {
		t.Fatal("expected nil delivery planner when active personal-agents package is absent")
	}

	// 3. Verified synthetic active package resolves cleanly, then fails closed after SHA-256 tampering.
	version := "v0.9.6-rc.6"
	asset := fmt.Sprintf("otto-plugin-personal-agents-%s-%s", runtime.GOOS, runtime.GOARCH)
	verDir := filepath.Join(root, "personal-agents", "versions", version)
	if err := os.MkdirAll(filepath.Join(verDir, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	noneDest := json.RawMessage(`{"type":"none"}`)
	wantHash, err := personalagents.DestinationReportHash(noneDest, automation.ReportHash("bridge check"))
	if err != nil {
		t.Fatal(err)
	}
	binData := []byte("#!/bin/sh\nIFS= read -r _\nprintf '{\"version\":1,\"output\":{\"value\":{\"report_hash\":\"" + wantHash + "\",\"unchanged\":false,\"deliver\":false,\"skipped_delivery\":false}}}\\n'\n")
	if err := os.WriteFile(filepath.Join(verDir, asset), binData, 0o755); err != nil {
		t.Fatal(err)
	}
	binSum := sha256.Sum256(binData)
	uiData := []byte(`{"entry":"personal-agents.mjs"}`)
	if err := os.WriteFile(filepath.Join(verDir, "ui", "manifest.json"), uiData, 0o644); err != nil {
		t.Fatal(err)
	}
	uiSum := sha256.Sum256(uiData)
	manifestRaw, _ := json.Marshal(map[string]any{
		"schema":          1,
		"plugin":          "personal-agents",
		"version":         version,
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"host_abi":        1,
		"worker_protocol": 1,
		"executable":      map[string]any{"file": asset, "sha256": hex.EncodeToString(binSum[:])},
		"ui":              map[string]any{"manifest": "ui/manifest.json", "sha256": hex.EncodeToString(uiSum[:])},
	})
	if err := os.WriteFile(filepath.Join(verDir, "otto-plugin.json"), manifestRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	manifestSum := sha256.Sum256(manifestRaw)
	archiveSum := sha256.Sum256([]byte("archive-fixture"))
	activeRaw, _ := json.Marshal(map[string]any{
		"version": version,
		"asset":   asset,
		"sha256":  hex.EncodeToString(binSum[:]),
		"package": map[string]any{
			"manifest":       "otto-plugin.json",
			"sha256":         hex.EncodeToString(manifestSum[:]),
			"archive_sha256": hex.EncodeToString(archiveSum[:]),
		},
	})
	if err := os.WriteFile(filepath.Join(root, "personal-agents", "active.json"), activeRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	p := resolveInstalledPersonalAgentsDeliveryPlanner(root, lookupOn, 2*time.Second)
	if p == nil {
		t.Fatal("expected negotiated delivery planner for verified active personal-agents package")
	}
	dec, err := p(context.Background(), personalagents.DeliveryPlanInput{
		Destination: noneDest,
		Mode:        "scheduled",
		Report:      "bridge check",
	})
	if err != nil {
		t.Fatalf("verified active delivery worker failed: %v", err)
	}
	if dec.ReportHash != wantHash || dec.Deliver || dec.SkippedDelivery {
		t.Fatalf("unexpected verified active no-send decision: %+v wantHash=%s", dec, wantHash)
	}
	if err := os.WriteFile(filepath.Join(verDir, asset), []byte("#!/bin/sh\necho tampered\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if p := resolveInstalledPersonalAgentsDeliveryPlanner(root, lookupOn, 2*time.Second); p != nil {
		t.Fatal("expected nil delivery planner after executable SHA-256 tampering")
	}

	// 4. Real pinned frozen rc.6 package (833b3dec...) resolves via canonical verification,
	//    strictly requires the known legacy decline on op="delivery" ("invalid cadence operation" ->
	//    "delivery worker declined plan") so native fallback stays proved, and wires cleanly into composeAssistant.
	activeRoot := os.Getenv("OTTO_TEST_PA_ACTIVE_ROOT")
	if activeRoot == "" {
		activeRoot = "/tmp/otto-agy-wails-pa-queue/personal-148/generated/active"
	}
	if _, err := os.Stat(filepath.Join(activeRoot, "personal-agents", "active.json")); err != nil {
		t.Fatalf("pinned rc.6 personal-agents active root missing: %v", err)
	}
	realPlanner := resolveInstalledPersonalAgentsDeliveryPlanner(activeRoot, lookupOn, 3*time.Second)
	if realPlanner == nil {
		t.Fatal("expected real rc.6 delivery planner when OTTO_ENABLE_PERSONAL_AGENTS_DELIVERY=1")
	}
	if _, rc6Err := realPlanner(context.Background(), personalagents.DeliveryPlanInput{
		Destination: noneDest,
		Mode:        "scheduled",
		Report:      "bridge check",
	}); rc6Err == nil || !strings.Contains(rc6Err.Error(), "delivery worker declined plan") {
		t.Fatalf("expected pinned rc.6 worker to decline legacy op=delivery cleanly, got err=%v", rc6Err)
	}

	af := newAssistantHostFixture(t)
	o := af.options
	o.DeliveryPlanner = realPlanner
	r, err := composeAssistant(af.base.base.ctx, af.base.base.store, af.base.base.tokens, af.base.base.policy, af.runtime.assistant.Manager(), af.base.base.bus, o)
	if err != nil {
		t.Fatalf("composeAssistant with DeliveryPlanner failed: %v", err)
	}
	t.Cleanup(func() {
		if cerr := r.Close(context.Background()); cerr != nil {
			t.Error(cerr)
		}
	})
	if r.started || r.engine == nil || r.agentsHTTP == nil {
		t.Fatal("expected inert composed assistant runtime with DeliveryPlanner wired")
	}
}
