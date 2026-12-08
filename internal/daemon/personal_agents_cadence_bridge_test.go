package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/automation"
	"otto/internal/chronotime"
	"otto/internal/identity"
	"otto/internal/personalagentsrepo"
	"otto/internal/workspaces"
)

func TestResolveInstalledPersonalAgentsCadencePreviewerToggleAndVerification(t *testing.T) {
	root := t.TempDir()
	lookupUnset := func(string) (string, bool) { return "", false }
	lookupOff := func(k string) (string, bool) {
		if k == envPersonalAgentsCadenceWorker {
			return "0", true
		}
		return "", false
	}
	lookupOn := func(k string) (string, bool) {
		if k == envPersonalAgentsCadenceWorker {
			return "1", true
		}
		return "", false
	}

	// 1. Default unset and explicit "0" return nil without touching filesystem.
	if p := resolveInstalledPersonalAgentsCadencePreviewer(root, lookupUnset, time.Second); p != nil {
		t.Fatal("expected nil previewer when OTTO_PERSONAL_AGENTS_CADENCE_WORKER is unset")
	}
	if p := resolveInstalledPersonalAgentsCadencePreviewer(root, lookupOff, time.Second); p != nil {
		t.Fatal("expected nil previewer when OTTO_PERSONAL_AGENTS_CADENCE_WORKER=0")
	}

	// 2. Enabled toggle with missing active package declines cleanly to nil.
	if p := resolveInstalledPersonalAgentsCadencePreviewer(root, lookupOn, time.Second); p != nil {
		t.Fatal("expected nil previewer when active personal-agents package is absent")
	}

	// 3. Seed a verified active worker package layout matching first_party_catalog.go.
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

	if p := resolveInstalledPersonalAgentsCadencePreviewer(root, lookupOn, 2*time.Second); p == nil {
		t.Fatal("expected negotiated cadence previewer for verified active personal-agents package")
	}

	// 4. Tampering with the executable breaks verification and declines cleanly to nil.
	if err := os.WriteFile(filepath.Join(verDir, asset), []byte("#!/bin/sh\necho tampered\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if p := resolveInstalledPersonalAgentsCadencePreviewer(root, lookupOn, 2*time.Second); p != nil {
		t.Fatal("expected nil previewer after executable SHA-256 tampering")
	}
}

func TestPersonalAgentsMountedRealRC6CadenceWorkerDisabledRefusalPreservesAgentRoutineState(t *testing.T) {
	activeRoot := os.Getenv("OTTO_TEST_PA_ACTIVE_ROOT")
	if activeRoot == "" {
		activeRoot = "/tmp/otto-agy-wails-pa-queue/personal-148/generated/active"
	}
	if _, err := os.Stat(filepath.Join(activeRoot, "personal-agents", "active.json")); err != nil {
		t.Fatalf("pinned rc.6 personal-agents active root missing: %v", err)
	}

	lookupOn := func(k string) (string, bool) {
		if k == envPersonalAgentsCadenceWorker {
			return "1", true
		}
		return "", false
	}
	lookupOff := func(k string) (string, bool) {
		if k == envPersonalAgentsCadenceWorker {
			return "0", true
		}
		return "", false
	}

	realPreviewer := resolveInstalledPersonalAgentsCadencePreviewer(activeRoot, lookupOn, 3*time.Second)
	if realPreviewer == nil {
		t.Fatal("expected real rc.6 personal-agents cadence previewer when OTTO_PERSONAL_AGENTS_CADENCE_WORKER=1")
	}
	if off := resolveInstalledPersonalAgentsCadencePreviewer(activeRoot, lookupOff, 3*time.Second); off != nil {
		t.Fatal("expected nil cadence previewer when OTTO_PERSONAL_AGENTS_CADENCE_WORKER=0")
	}

	af := newAssistantHostFixture(t)
	b := af.base.base
	ws := b.session.WorkspaceID
	ctx := b.ctx

	var workerCalls, workerOK, refusedCalls atomic.Int32
	observedReal := func(c context.Context, spec json.RawMessage, tz string, from chronotime.Time, limit int) ([]string, error) {
		workerCalls.Add(1)
		fires, err := realPreviewer(c, spec, tz, from, limit)
		if err == nil && fires != nil {
			workerOK.Add(1)
		}
		return fires, err
	}
	refusingPreviewer := func(context.Context, json.RawMessage, string, chronotime.Time, int) ([]string, error) {
		refusedCalls.Add(1)
		return nil, errors.New("disabled installed runtime refused")
	}

	oOn := af.base.options
	oOn.Database = af.options.Database
	oOn.CadencePreviewer = observedReal
	autoOn, err := composeAutomation(ctx, b.store, b.tokens, b.policy, b.manager, b.providers, b.bus, oOn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(autoOn.Close)
	hOn := dispatchAutomation(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), autoOn)

	// Default disabled runtime (CadencePreviewer == nil) is already mounted on af.base.handler.
	hOff := af.base.handler

	oRefused := oOn
	oRefused.CadencePreviewer = refusingPreviewer
	autoRefused, err := composeAutomation(ctx, b.store, b.tokens, b.policy, b.manager, b.providers, b.bus, oRefused)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(autoRefused.Close)
	hRefused := dispatchAutomation(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), autoRefused)

	// Seed saved Personal Agent + Routine + Scheduled Task on the shared SQLite store (zero sends).
	w := usageHostRequest(af.handler, "POST", "/api/v1/workspaces/"+ws+"/personal-agents", `{"name":"P430 Saved Agent","provider":"codex","delivery":{"type":"none"},"enabled":true}`, b.token)
	status(t, w, 200)
	var savedAgent personalagentsrepo.PersonalAgent
	if err := json.Unmarshal(w.Body.Bytes(), &savedAgent); err != nil {
		t.Fatal(err)
	}

	w = usageHostRequest(af.handler, "POST", "/api/v1/personal-agents/"+savedAgent.ID+"/schedules", `{"schedule":{"cadence":"daily","at":"02:30"},"timezone":"America/New_York","directive":"check queue health","enabled":true}`, b.token)
	status(t, w, 200)
	var savedRoutine personalagentsrepo.PersonalAgentSchedule
	if err := json.Unmarshal(w.Body.Bytes(), &savedRoutine); err != nil {
		t.Fatal(err)
	}

	w = usageHostRequest(hOff, "POST", "/api/v1/workspaces/"+ws+"/scheduled-tasks", `{"name":"P430 Saved Task","provider":"shell","prompt":"never run","enabled":true,"schedule":{"cadence":"daily","at":"02:30"},"timezone":"America/New_York","destination":{"type":"none"}}`, b.token)
	status(t, w, 200)
	var savedTask automation.ScheduledTask
	if err := json.Unmarshal(w.Body.Bytes(), &savedTask); err != nil {
		t.Fatal(err)
	}

	paRepo := personalagentsrepo.New(b.store)
	taskRepo := automation.NewScheduledTasksRepo(b.store)
	agentBefore, err := paRepo.Get(ctx, savedAgent.ID)
	if err != nil {
		t.Fatal(err)
	}
	routineBefore, err := paRepo.GetSchedule(ctx, savedRoutine.ID)
	if err != nil {
		t.Fatal(err)
	}
	taskBefore, err := taskRepo.Get(ctx, savedTask.ID)
	if err != nil {
		t.Fatal(err)
	}

	const previewPath = "/api/v1/scheduled-tasks/preview"
	const secretProbe = "syn-pa430-never-leaks-to-worker"
	previewBody := `{"schedule":{"cadence":"daily","at":"02:30","secret_probe":"` + secretProbe + `"},"timezone":"America/New_York"}`

	// 1. Auth, role, method, and validation denials must fail BEFORE invoking worker (workerCalls == 0).
	status(t, usageHostRequest(hOn, "POST", previewPath, previewBody, ""), 401)
	if workerCalls.Load() != 0 {
		t.Fatalf("unauthenticated preview invoked worker: calls=%d", workerCalls.Load())
	}
	viewer, err := identity.New(b.store).Create(ctx, "pa430-viewer", "not-used", "pa430-viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.policy.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.ScheduledTasks, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(b.store).SetMember(ctx, ws, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	viewerTok, err := b.tokens.Issue(ctx, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	status(t, usageHostRequest(hOn, "POST", previewPath, previewBody, viewerTok), 403)
	if workerCalls.Load() != 0 {
		t.Fatalf("viewer preview invoked worker: calls=%d", workerCalls.Load())
	}
	status(t, usageHostRequest(hOn, "GET", previewPath, "", b.token), 405)
	if workerCalls.Load() != 0 {
		t.Fatalf("GET /preview invoked worker: calls=%d", workerCalls.Load())
	}
	status(t, usageHostRequest(hOn, "POST", previewPath, `{"schedule":{"cadence":"interval","every_min":1},"timezone":"UTC"}`, b.token), 400)
	if workerCalls.Load() != 0 {
		t.Fatalf("invalid cadence preview invoked worker: calls=%d", workerCalls.Load())
	}

	// 2. Authorized POST /preview invokes REAL installed rc.6 worker (workerOK == 1).
	gotOn := usageHostRequest(hOn, "POST", previewPath, previewBody, b.token)
	status(t, gotOn, 200)
	if workerOK.Load() != 1 || workerCalls.Load() != 1 {
		t.Fatalf("expected real rc.6 worker execution once, got calls=%d ok=%d", workerCalls.Load(), workerOK.Load())
	}
	if bytes.Contains(gotOn.Body.Bytes(), []byte(secretProbe)) {
		t.Fatal("worker-on preview response leaked secret probe")
	}

	// 3. Disabled runtime (CadencePreviewer == nil) runs native compatibility path byte-identically without calling worker.
	gotOff := usageHostRequest(hOff, "POST", previewPath, previewBody, b.token)
	status(t, gotOff, 200)
	if workerCalls.Load() != 1 {
		t.Fatalf("disabled runtime unexpectedly invoked worker: calls=%d", workerCalls.Load())
	}
	if !bytes.Equal(bytes.TrimSpace(gotOn.Body.Bytes()), bytes.TrimSpace(gotOff.Body.Bytes())) {
		t.Fatalf("worker-on and disabled native preview diverged:\non =%s\noff=%s", gotOn.Body.String(), gotOff.Body.String())
	}

	// 4. Refused/tampered runtime declines cleanly to native fallback with identical output.
	gotRefused := usageHostRequest(hRefused, "POST", previewPath, previewBody, b.token)
	status(t, gotRefused, 200)
	if refusedCalls.Load() != 1 {
		t.Fatalf("expected refusing runtime seam to be consulted once, got %d", refusedCalls.Load())
	}
	if !bytes.Equal(bytes.TrimSpace(gotRefused.Body.Bytes()), bytes.TrimSpace(gotOff.Body.Bytes())) {
		t.Fatalf("refused runtime fallback diverged from native:\nrefused=%s\nnative =%s", gotRefused.Body.String(), gotOff.Body.String())
	}

	// 5. Saved Personal Agent, Routine, and Scheduled Task rows remain 100% preserved across worker/disabled/refusal calls.
	agentAfter, err := paRepo.Get(ctx, savedAgent.ID)
	if err != nil {
		t.Fatal(err)
	}
	routineAfter, err := paRepo.GetSchedule(ctx, savedRoutine.ID)
	if err != nil {
		t.Fatal(err)
	}
	taskAfter, err := taskRepo.Get(ctx, savedTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(agentAfter, agentBefore) {
		t.Fatalf("saved agent mutated across preview calls:\nbefore=%+v\nafter =%+v", agentBefore, agentAfter)
	}
	if !reflect.DeepEqual(routineAfter, routineBefore) {
		t.Fatalf("saved routine mutated across preview calls:\nbefore=%+v\nafter =%+v", routineBefore, routineAfter)
	}
	if !reflect.DeepEqual(taskAfter, taskBefore) {
		t.Fatalf("saved scheduled task mutated across preview calls:\nbefore=%+v\nafter =%+v", taskBefore, taskAfter)
	}
	if runs, err := paRepo.ListRuns(ctx, savedAgent.ID, 10); err != nil || len(runs) != 0 {
		t.Fatalf("unexpected personal agent runs admitted during preview: len=%d err=%v", len(runs), err)
	}
	if runs, err := taskRepo.ListRuns(ctx, savedTask.ID, 10); err != nil || len(runs) != 0 {
		t.Fatalf("unexpected scheduled task runs admitted during preview: len=%d err=%v", len(runs), err)
	}

	// 6. Disabled routine/agent refuses execution under disabled worker mode while preserving routine state.
	w = usageHostRequest(af.handler, "PATCH", "/api/v1/personal-agents/schedules/"+savedRoutine.ID, `{"enabled":false}`, b.token)
	status(t, w, 200)
	disabledBefore, err := paRepo.GetSchedule(ctx, savedRoutine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if disabledBefore.Enabled {
		t.Fatal("expected routine enabled=false after PATCH")
	}
	if err := af.runtime.engine.Tick(ctx); err != nil {
		t.Fatalf("engine tick with disabled routine failed: %v", err)
	}
	disabledAfter, err := paRepo.GetSchedule(ctx, savedRoutine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(disabledAfter, disabledBefore) {
		t.Fatalf("disabled routine state mutated on tick:\nbefore=%+v\nafter =%+v", disabledBefore, disabledAfter)
	}
	if runs, err := paRepo.ListRuns(ctx, savedAgent.ID, 10); err != nil || len(runs) != 0 {
		t.Fatalf("disabled routine admitted run: len=%d err=%v", len(runs), err)
	}
	w = usageHostRequest(af.handler, "GET", "/api/v1/personal-agents/"+savedAgent.ID+"/routines", "", b.token)
	status(t, w, 200)
	var routinesResp struct {
		Routines []struct {
			ID       string   `json:"id"`
			Enabled  bool     `json:"enabled"`
			NextRuns []string `json:"next_runs"`
		} `json:"routines"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &routinesResp); err != nil {
		t.Fatal(err)
	}
	if len(routinesResp.Routines) != 1 || routinesResp.Routines[0].ID != savedRoutine.ID || routinesResp.Routines[0].Enabled || len(routinesResp.Routines[0].NextRuns) != 0 {
		t.Fatalf("disabled routine view drifted: %s", w.Body.String())
	}
}
