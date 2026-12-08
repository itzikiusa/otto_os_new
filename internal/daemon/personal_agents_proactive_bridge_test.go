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
	"testing"
	"time"

	"otto/internal/chronotime"
	"otto/internal/personalagents"
	"otto/internal/personalagentsrepo"
)

func TestResolveInstalledPersonalAgentsProactivePlannerToggleAndRealRC6Bridge(t *testing.T) {
	root := t.TempDir()
	lookupUnset := func(string) (string, bool) { return "", false }
	lookupOff := func(k string) (string, bool) {
		if k == envPersonalAgentsProactiveWorker {
			return "0", true
		}
		return "", false
	}
	lookupOn := func(k string) (string, bool) {
		if k == envPersonalAgentsProactiveWorker {
			return "1", true
		}
		return "", false
	}

	// 1. Default unset and explicit "0" return nil without touching filesystem.
	if p := resolveInstalledPersonalAgentsProactivePlanner(root, lookupUnset, time.Second); p != nil {
		t.Fatal("expected nil proactive planner when OTTO_PERSONAL_AGENTS_PROACTIVE_WORKER is unset")
	}
	if p := resolveInstalledPersonalAgentsProactivePlanner(root, lookupOff, time.Second); p != nil {
		t.Fatal("expected nil proactive planner when OTTO_PERSONAL_AGENTS_PROACTIVE_WORKER=0")
	}

	// 2. Enabled toggle with missing active package declines cleanly to nil.
	if p := resolveInstalledPersonalAgentsProactivePlanner(root, lookupOn, time.Second); p != nil {
		t.Fatal("expected nil proactive planner when active personal-agents package is absent")
	}

	// 3. Verified synthetic active package resolves cleanly, then fails closed after SHA-256 tampering.
	version := "v0.9.6-rc.6"
	asset := fmt.Sprintf("otto-plugin-personal-agents-%s-%s", runtime.GOOS, runtime.GOARCH)
	verDir := filepath.Join(root, "personal-agents", "versions", version)
	if err := os.MkdirAll(filepath.Join(verDir, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	binData := []byte("#!/bin/sh\nexit 0\n")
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

	if p := resolveInstalledPersonalAgentsProactivePlanner(root, lookupOn, 2*time.Second); p == nil {
		t.Fatal("expected negotiated proactive planner for verified active personal-agents package")
	}
	if err := os.WriteFile(filepath.Join(verDir, asset), []byte("#!/bin/sh\necho tampered\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if p := resolveInstalledPersonalAgentsProactivePlanner(root, lookupOn, 2*time.Second); p != nil {
		t.Fatal("expected nil proactive planner after executable SHA-256 tampering")
	}

	// 4. Real pinned frozen rc.6 package (833b3dec...) resolves, executes op="plan" proactive live
	//    matching native NextProactiveGoal, and wires cleanly into composeAssistant.
	activeRoot := os.Getenv("OTTO_TEST_PA_ACTIVE_ROOT")
	if activeRoot == "" {
		activeRoot = "/tmp/otto-agy-wails-pa-queue/personal-148/generated/active"
	}
	if _, err := os.Stat(filepath.Join(activeRoot, "personal-agents", "active.json")); err != nil {
		t.Fatalf("pinned rc.6 personal-agents active root missing: %v", err)
	}
	realPlanner := resolveInstalledPersonalAgentsProactivePlanner(activeRoot, lookupOn, 3*time.Second)
	if realPlanner == nil {
		t.Fatal("expected real rc.6 proactive planner when OTTO_PERSONAL_AGENTS_PROACTIVE_WORKER=1")
	}
	now, err := chronotime.ParseRFC3339("2026-10-03T12:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	g1Last := "2026-10-03T00:00:00Z"
	picked, err := realPlanner(context.Background(), []personalagents.ProactivePlanInput{{
		Used: 0,
		Autonomy: personalagentsrepo.AgentAutonomy{
			Proactive: personalagentsrepo.ProactiveConfig{Enabled: true, RunsPerDay: 4, MaxMinutes: 15},
			Goals: []personalagentsrepo.StandingGoal{
				{ID: "g1", Text: "earlier goal", Enabled: true, LastRunAt: &g1Last},
				{ID: "g2", Text: "never-run goal", Enabled: true, LastRunAt: nil},
			},
		},
	}}, now)
	if err != nil {
		t.Fatalf("real rc.6 proactive planner failed: %v", err)
	}
	if len(picked) != 1 || picked[0] == nil || *picked[0] != "g2" {
		t.Fatalf("unexpected real rc.6 proactive goal pick: %v", picked)
	}

	af := newAssistantHostFixture(t)
	o := af.options
	o.ProactivePlanner = realPlanner
	r, err := composeAssistant(af.base.base.ctx, af.base.base.store, af.base.base.tokens, af.base.base.policy, af.runtime.assistant.Manager(), af.base.base.bus, o)
	if err != nil {
		t.Fatalf("composeAssistant with ProactivePlanner failed: %v", err)
	}
	t.Cleanup(func() {
		if cerr := r.Close(context.Background()); cerr != nil {
			t.Error(cerr)
		}
	})
	if r.started || r.engine == nil || r.agentsHTTP == nil {
		t.Fatal("expected inert composed assistant runtime with ProactivePlanner wired")
	}
}
