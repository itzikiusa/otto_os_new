package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"otto/internal/apiclient"
	"otto/internal/secrets"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/workspaces"
)

const rc7PinnedActiveRoot = "/private/tmp/otto-agy-wails-api-queue/api-rc7-effect-loop-repack/generated/active"

func requireRC7ActiveRoot(t *testing.T) string {
	t.Helper()
	if st, err := os.Stat(filepath.Join(rc7PinnedActiveRoot, "api", "active.json")); err != nil || !st.Mode().IsRegular() {
		t.Skipf("pinned RC7 active root unavailable at %s: %v", rc7PinnedActiveRoot, err)
	}
	return rc7PinnedActiveRoot
}

func daemonProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func daemonProcessRSSKB(pid int) int {
	out, err := exec.Command("/bin/ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

func copyDirRecursive(t *testing.T, src, dst string) {
	t.Helper()
	if err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, info.Mode())
	}); err != nil {
		t.Fatal(err)
	}
}

func copyRC7ActiveTreeToTemp(t *testing.T, srcRoot string) string {
	t.Helper()
	dstRoot := t.TempDir()
	copyDirRecursive(t, filepath.Join(srcRoot, "api"), filepath.Join(dstRoot, "api"))
	return dstRoot
}

func TestAPIClientPersistentWorkerToggleDefaultOffSelectiveGatingAndDisabledEdition(t *testing.T) {
	activeRoot := requireRC7ActiveRoot(t)

	// 1. Default OFF (OTTO_API_WORKER_PERSISTENT unset or "0") preserves exact one-shot / native behavior.
	offEnv := map[string]string{
		"OTTO_API_OPENAPI_WORKER":         "1",
		"OTTO_API_AUTOMATION_STEP_WORKER": "1",
		"OTTO_API_CURL_IMPORT_WORKER":     "1",
	}
	wOff := resolveInstalledAPIWorkers(activeRoot, nil, func(k string) (string, bool) { v, ok := offEnv[k]; return v, ok }, 2*time.Second)
	if wOff.persistent != nil {
		wOff.persistent.Close()
		t.Fatal("expected nil persistent worker session when OTTO_API_WORKER_PERSISTENT is unset")
	}
	if wOff.openAPIExporter == nil || wOff.stepEvaluator == nil || wOff.curlImporter == nil {
		t.Fatal("expected existing one-shot workers when individually enabled and persistent=OFF")
	}

	// 2. Selective gating: OTTO_API_WORKER_PERSISTENT=1 enables ONLY ops whose own toggle is "1".
	selEnv := map[string]string{
		"OTTO_API_WORKER_PERSISTENT":      "1",
		"OTTO_API_OPENAPI_WORKER":         "1",
		"OTTO_API_AUTOMATION_STEP_WORKER": "0",
		"OTTO_API_CURL_IMPORT_WORKER":     "0",
	}
	wSel := resolveInstalledAPIWorkers(activeRoot, nil, func(k string) (string, bool) { v, ok := selEnv[k]; return v, ok }, 2*time.Second)
	if wSel.persistent == nil {
		t.Fatal("expected shared persistent session when OTTO_API_WORKER_PERSISTENT=1 and OpenAPI=1")
	}
	defer wSel.persistent.Close()
	if wSel.openAPIExporter == nil || wSel.stepEvaluator != nil || wSel.curlImporter != nil {
		t.Fatalf("selective gating mismatch: openAPI=%v step=%v curl=%v", wSel.openAPIExporter != nil, wSel.stepEvaluator != nil, wSel.curlImporter != nil)
	}

	// 3. Disabled edition never allocates a persistent worker session.
	disEnv := map[string]string{
		"OTTO_API_CLIENT_EDITION":         "disabled",
		"OTTO_API_WORKER_PERSISTENT":      "1",
		"OTTO_API_OPENAPI_WORKER":         "1",
		"OTTO_API_AUTOMATION_STEP_WORKER": "1",
		"OTTO_API_CURL_IMPORT_WORKER":     "1",
	}
	wDis := resolveInstalledAPIWorkers(activeRoot, nil, func(k string) (string, bool) { v, ok := disEnv[k]; return v, ok }, 2*time.Second)
	if wDis.persistent != nil || wDis.openAPIExporter != nil || wDis.stepEvaluator != nil || wDis.curlImporter != nil {
		if wDis.persistent != nil {
			wDis.persistent.Close()
		}
		t.Fatal("disabled edition must not resolve any API worker")
	}
}

func TestAPIClientPersistentWorkerMountedOrdinaryTrafficSameRC7PIDAndShutdown(t *testing.T) {
	activeRoot := requireRC7ActiveRoot(t)
	const (
		savedBasicSecret  = "syn-mounted-persistent-basic-9911"
		savedHeaderSecret = "syn-mounted-persistent-header-8822"
		inlineCurlSecret  = "syn-mounted-persistent-curl-7733"
	)

	// 1. Default OFF mounted boot has nil persistentWorker.
	fOff := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.Environment = []string{
			"OTTO_FIRST_PARTY_PLUGIN_DIR=" + activeRoot,
			"OTTO_API_OPENAPI_WORKER=1",
		}
	})
	if fOff.app.apiClient.persistentWorker != nil {
		t.Fatal("expected nil persistentWorker on default-OFF daemon boot")
	}

	// 2. Opt-in ON mounted boot shares ONE exact RC7 worker PID across OpenAPI, Automation, and Curl.
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = vault
		o.Environment = []string{
			"OTTO_FIRST_PARTY_PLUGIN_DIR=" + activeRoot,
			"OTTO_API_WORKER_PERSISTENT=1",
			"OTTO_API_OPENAPI_WORKER=1",
			"OTTO_API_AUTOMATION_STEP_WORKER=1",
			"OTTO_API_CURL_IMPORT_WORKER=1",
		}
	})
	if f.app.apiClient == nil || f.app.apiClient.persistentWorker == nil {
		t.Fatal("expected persistentWorker on opt-in daemon boot")
	}
	if pid := f.app.apiClient.persistentWorker.ActivePID(); pid != 0 {
		t.Fatalf("expected lazy spawn (ActivePID==0 before first traffic), got %d", pid)
	}

	owner, token := seedAccount(t, f, "api-persist-owner", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Persistent Worker WS", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/"

	var peerHits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peerHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"order_id":"ord-rc7-99"}`)
	}))
	defer peer.Close()

	// Seed collection + saved requests (with Basic secret + sensitive header + scripts) + 2-step automation.
	colRec := call(t, f.app.handler, "POST", base+"collections", `{"name":"Mounted Persistent Orders"}`, token, nil)
	status(t, colRec, 200)
	var col apiclient.Collection
	if err := json.Unmarshal(colRec.Body.Bytes(), &col); err != nil {
		t.Fatal(err)
	}

	req1Raw, _ := json.Marshal(map[string]any{
		"collection_id": col.ID,
		"name":          "Create Order",
		"method":        "POST",
		"url":           peer.URL + "/v1/orders",
		"body_mode":     "json",
		"body":          `{"sku":"a"}`,
		"auth":          map[string]any{"type": "basic", "username": "svc", "password": savedBasicSecret},
		"headers": []any{
			map[string]any{"key": "Authorization", "value": "Bearer " + savedHeaderSecret, "enabled": true},
			map[string]any{"key": "Accept", "value": "application/json", "enabled": true},
		},
		"extras": map[string]any{"docs_md": "ordinary docs"},
	})
	r1Rec := call(t, f.app.handler, "POST", base+"requests", string(req1Raw), token, nil)
	status(t, r1Rec, 200)
	var r1 apiclient.Request
	if err := json.Unmarshal(r1Rec.Body.Bytes(), &r1); err != nil {
		t.Fatal(err)
	}

	req2Raw, _ := json.Marshal(map[string]any{
		"collection_id": col.ID,
		"name":          "Get Order",
		"method":        "GET",
		"url":           peer.URL + "/v1/orders/{{order_id}}",
		"body_mode":     "none",
	})
	r2Rec := call(t, f.app.handler, "POST", base+"requests", string(req2Raw), token, nil)
	status(t, r2Rec, 200)
	var r2 apiclient.Request
	if err := json.Unmarshal(r2Rec.Body.Bytes(), &r2); err != nil {
		t.Fatal(err)
	}

	autoRaw, _ := json.Marshal(map[string]any{
		"name": "Mounted 2-Step",
		"steps": []any{
			map[string]any{
				"request_id": r1.ID,
				"assertions": []any{map[string]any{"kind": "status", "op": "eq", "value": 200}},
				"extract":    []any{map[string]any{"var": "order_id", "path": "order_id"}},
			},
			map[string]any{
				"request_id": r2.ID,
				"assertions": []any{map[string]any{"kind": "status", "op": "eq", "value": 200}},
			},
		},
	})
	autoRec := call(t, f.app.handler, "POST", base+"automations", string(autoRaw), token, nil)
	status(t, autoRec, 200)
	var auto apiclient.Automation
	if err := json.Unmarshal(autoRec.Body.Bytes(), &auto); err != nil {
		t.Fatal(err)
	}

	// Endpoint 1: ordinary GET /collections/{id}/openapi -> spawns RC7 worker once, byte-identical to native, zero secrets!
	oaRec := call(t, f.app.handler, "GET", base+"collections/"+col.ID+"/openapi", "", token, nil)
	status(t, oaRec, 200)
	if strings.Contains(oaRec.Body.String(), savedBasicSecret) || strings.Contains(oaRec.Body.String(), savedHeaderSecret) {
		t.Fatalf("OpenAPI export leaked secret: %s", oaRec.Body.String())
	}
	colReqs, err := f.app.apiClient.repo.ListRequests(context.Background(), ws.ID, &col.ID)
	if err != nil {
		t.Fatal(err)
	}
	nativeOA, _ := json.Marshal(apiclient.CollectionToOpenAPI(col, colReqs))
	var workerMap, nativeMap map[string]any
	_ = json.Unmarshal(oaRec.Body.Bytes(), &workerMap)
	_ = json.Unmarshal(nativeOA, &nativeMap)
	wNorm, _ := json.Marshal(workerMap)
	nNorm, _ := json.Marshal(nativeMap)
	if sha256.Sum256(wNorm) != sha256.Sum256(nNorm) {
		t.Fatalf("mounted OpenAPI diverged from native: worker=%s native=%s", wNorm, nNorm)
	}
	pid1 := f.app.apiClient.persistentWorker.ActivePID()
	if pid1 <= 0 || !daemonProcessAlive(pid1) {
		t.Fatalf("expected live RC7 PID after OpenAPI endpoint, got %d", pid1)
	}

	// Endpoint 2: ordinary POST /automations/{id}/runs -> reuses EXACT SAME RC7 PID!
	runRec := call(t, f.app.handler, "POST", base+"automations/"+auto.ID+"/runs", `{"stop_on_failure":true}`, token, nil)
	if runRec.Code != 200 && runRec.Code != 201 {
		t.Fatalf("start automation run failed: %d %s", runRec.Code, runRec.Body.String())
	}
	var started apiclient.AutomationRun
	if err := json.Unmarshal(runRec.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var finished apiclient.AutomationRun
	for time.Now().Before(deadline) {
		pollRec := call(t, f.app.handler, "GET", base+"automation-runs/"+started.ID, "", token, nil)
		status(t, pollRec, 200)
		_ = json.Unmarshal(pollRec.Body.Bytes(), &finished)
		if finished.Status != "running" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if finished.Status != "passed" || !finished.Report.Passed || len(finished.Report.Steps) != 2 {
		t.Fatalf("mounted 2-step automation did not pass: %+v", finished)
	}
	if peerHits.Load() != 2 {
		t.Fatalf("expected 2 loopback sends, got %d", peerHits.Load())
	}
	pid2 := f.app.apiClient.persistentWorker.ActivePID()
	if pid2 != pid1 {
		t.Fatalf("expected automation endpoint to reuse RC7 PID %d, got %d", pid1, pid2)
	}

	// Endpoint 3: ordinary POST /api/v1/api-client/import-curl (safe + credential-bearing fallback) -> SAME RC7 PID!
	curlRec := call(t, f.app.handler, "POST", "/api/v1/api-client/import-curl", `{"curl":"curl -X POST https://api.example.invalid/v1/items -H 'Content-Type: application/json' -d '{\"n\":1}'"}`, token, nil)
	status(t, curlRec, 200)
	pid3 := f.app.apiClient.persistentWorker.ActivePID()
	if pid3 != pid1 {
		t.Fatalf("expected curl-import endpoint to reuse RC7 PID %d, got %d", pid1, pid3)
	}
	credCurlRaw, _ := json.Marshal(map[string]any{"curl": "curl -u alice:" + inlineCurlSecret + " https://api.example.invalid/v1/private"})
	credRec := call(t, f.app.handler, "POST", "/api/v1/api-client/import-curl", string(credCurlRaw), token, nil)
	status(t, credRec, 200)
	if pid4 := f.app.apiClient.persistentWorker.ActivePID(); pid4 != pid1 {
		t.Fatalf("credential curl native fallback disturbed RC7 PID %d -> %d", pid1, pid4)
	}

	rssKB := daemonProcessRSSKB(pid1)
	t.Logf("MOUNTED_RC7_PERSISTENT_PROOF pid=%d rss_kb=%d openapi_sha256=%x peer_hits=%d", pid1, rssKB, sha256.Sum256(wNorm), peerHits.Load())

	// App Close() must promptly tear down & reap the live RC7 child process!
	f.app.Close()
	if f.app.apiClient.persistentWorker.ActivePID() != 0 || daemonProcessAlive(pid1) {
		t.Fatalf("RC7 child PID %d survived app.Close()", pid1)
	}
}

func TestAPIClientPersistentWorkerPromptTeardownOnPackageSwitchAndEditionDisable(t *testing.T) {
	activeRoot := requireRC7ActiveRoot(t)
	tmpActive := copyRC7ActiveTreeToTemp(t, activeRoot)

	// Prepare a second attested version v0.9.6-rc.77 beside v0.9.6-rc.7 (with matching manifest version & sha256).
	altVer := "v0.9.6-rc.77"
	srcVerDir := filepath.Join(tmpActive, "api", "versions", "v0.9.6-rc.7")
	altVerDir := filepath.Join(tmpActive, "api", "versions", altVer)
	copyDirRecursive(t, srcVerDir, altVerDir)
	altManifestPath := filepath.Join(altVerDir, "otto-plugin.json")
	altManifestRaw, err := os.ReadFile(altManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	altManifestUpdated := strings.Replace(string(altManifestRaw), `"v0.9.6-rc.7"`, `"`+altVer+`"`, 1)
	if err := os.WriteFile(altManifestPath, []byte(altManifestUpdated), 0o600); err != nil {
		t.Fatal(err)
	}
	altManifestSum := sha256.Sum256([]byte(altManifestUpdated))
	altManifestHex := hex.EncodeToString(altManifestSum[:])

	edition := "enabled"
	lookup := func(key string) (string, bool) {
		switch key {
		case envAPIWorkerPersistent, envAPIOpenAPIWorker:
			return "1", true
		case envAPIClientEdition:
			return edition, true
		default:
			return "", false
		}
	}

	workers := resolveInstalledAPIWorkers(tmpActive, spa.NewFirstPartyPluginUI(tmpActive), lookup, 2*time.Second)
	if workers.persistent == nil || workers.openAPIExporter == nil {
		t.Fatal("expected persistent OpenAPI exporter on temp active root")
	}
	defer workers.persistent.Close()

	col := apiclient.Collection{Name: "Switch Test"}
	reqs := []apiclient.Request{{Name: "Ping", Method: "GET", URL: "https://api.example.invalid/ping"}}
	if _, err := workers.openAPIExporter(context.Background(), col, reqs); err != nil {
		t.Fatalf("initial export failed: %v", err)
	}
	pidA := workers.persistent.ActivePID()
	if pidA <= 0 || !daemonProcessAlive(pidA) {
		t.Fatalf("expected live pidA, got %d", pidA)
	}

	// Switch active.json to v0.9.6-rc.7-alt -> must promptly tear down pidA and spawn pidB != pidA.
	activeBytes, err := os.ReadFile(filepath.Join(tmpActive, "api", "active.json"))
	if err != nil {
		t.Fatal(err)
	}
	var sel map[string]any
	if err := json.Unmarshal(activeBytes, &sel); err != nil {
		t.Fatal(err)
	}
	sel["version"] = altVer
	if pkg, ok := sel["package"].(map[string]any); ok {
		pkg["sha256"] = altManifestHex
	}
	updated, _ := json.Marshal(sel)
	if err := os.WriteFile(filepath.Join(tmpActive, "api", "active.json"), updated, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := workers.openAPIExporter(context.Background(), col, reqs); err != nil {
		t.Fatalf("export after package switch failed: %v", err)
	}
	pidB := workers.persistent.ActivePID()
	if pidB <= 0 || pidB == pidA || daemonProcessAlive(pidA) {
		t.Fatalf("expected package switch to reap pidA=%d and spawn distinct pidB (got %d)", pidA, pidB)
	}

	// Flip edition to disabled -> next call promptly tears down pidB and declines cleanly!
	edition = "disabled"
	if _, err := workers.openAPIExporter(context.Background(), col, reqs); err == nil {
		t.Fatal("expected exporter decline once edition disabled")
	}
	if workers.persistent.ActivePID() != 0 || daemonProcessAlive(pidB) {
		t.Fatalf("expected edition disable to promptly tear down pidB=%d", pidB)
	}
}

func TestAPIClientPersistentWorkerSharedVerifierTamperSymlinkConcurrentAndIdle(t *testing.T) {
	activeRoot := requireRC7ActiveRoot(t)
	tmpActive := copyRC7ActiveTreeToTemp(t, activeRoot)

	// Prepare attested second version v0.9.6-rc.77 beside v0.9.6-rc.7.
	altVer := "v0.9.6-rc.77"
	srcVerDir := filepath.Join(tmpActive, "api", "versions", "v0.9.6-rc.7")
	altVerDir := filepath.Join(tmpActive, "api", "versions", altVer)
	copyDirRecursive(t, srcVerDir, altVerDir)
	altManifestPath := filepath.Join(altVerDir, "otto-plugin.json")
	altManifestRaw, err := os.ReadFile(altManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	altManifestUpdated := strings.Replace(string(altManifestRaw), `"v0.9.6-rc.7"`, `"`+altVer+`"`, 1)
	if err := os.WriteFile(altManifestPath, []byte(altManifestUpdated), 0o600); err != nil {
		t.Fatal(err)
	}
	altManifestSum := sha256.Sum256([]byte(altManifestUpdated))
	altManifestHex := hex.EncodeToString(altManifestSum[:])

	lookup := func(key string) (string, bool) {
		switch key {
		case envAPIWorkerPersistent, envAPIOpenAPIWorker, envAPIAutomationStepWorker, envAPICurlImportWorker:
			return "1", true
		default:
			return "", false
		}
	}

	packages := spa.NewFirstPartyPluginUI(tmpActive)
	workers := resolveInstalledAPIWorkers(tmpActive, packages, lookup, 2*time.Second)
	if workers.persistent == nil || workers.openAPIExporter == nil || workers.curlImporter == nil {
		t.Fatal("expected attested persistent workers on temp RC7 active root")
	}
	defer workers.persistent.Close()

	col := apiclient.Collection{Name: "Shared Verifier Test"}
	reqs := []apiclient.Request{{Name: "Ping", Method: "GET", URL: "https://api.example.invalid/ping"}}

	// 1. Warm calls reuse exact same RC7 PID without re-spawning.
	if _, err := workers.openAPIExporter(context.Background(), col, reqs); err != nil {
		t.Fatalf("initial export failed: %v", err)
	}
	pid1 := workers.persistent.ActivePID()
	if pid1 <= 0 || !daemonProcessAlive(pid1) {
		t.Fatalf("expected live pid1, got %d", pid1)
	}
	for i := 0; i < 4; i++ {
		if _, err := workers.openAPIExporter(context.Background(), col, reqs); err != nil {
			t.Fatalf("warm export %d failed: %v", i, err)
		}
		if got := workers.persistent.ActivePID(); got != pid1 {
			t.Fatalf("expected warm call %d to reuse pid %d, got %d", i, pid1, got)
		}
	}

	// 2. Concurrent mixed burst while active.json switches to v0.9.6-rc.77 -> zero leaked children.
	activePath := filepath.Join(tmpActive, "api", "active.json")
	activeBytes, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	var sel map[string]any
	if err := json.Unmarshal(activeBytes, &sel); err != nil {
		t.Fatal(err)
	}
	sel["version"] = altVer
	if pkg, ok := sel["package"].(map[string]any); ok {
		pkg["sha256"] = altManifestHex
	}
	updatedActive, _ := json.Marshal(sel)

	const callers = 8
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if id == callers/2 {
				tmpSel := activePath + ".switch"
				if err := os.WriteFile(tmpSel, updatedActive, 0o600); err != nil {
					errs <- err
					return
				}
				if err := os.Rename(tmpSel, activePath); err != nil {
					errs <- err
					return
				}
			}
			if id%2 == 0 {
				if _, err := workers.openAPIExporter(context.Background(), col, reqs); err != nil {
					errs <- err
				}
			} else {
				if _, err := workers.curlImporter(context.Background(), "curl https://api.example.invalid/ping"); err != nil {
					errs <- err
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent burst during valid switch failed: %v", err)
	}
	pid2 := workers.persistent.ActivePID()
	if pid2 <= 0 || pid2 == pid1 || daemonProcessAlive(pid1) {
		t.Fatalf("expected valid switch to replace pid1=%d with distinct pid2 (got %d)", pid1, pid2)
	}
	if _, err := workers.openAPIExporter(context.Background(), col, reqs); err != nil {
		t.Fatalf("post-switch warm export failed: %v", err)
	}
	if got := workers.persistent.ActivePID(); got != pid2 {
		t.Fatalf("expected post-switch warm export to reuse pid2=%d, got %d", pid2, got)
	}

	// 3. Same-size + mtime-forged tamper on v2 executable -> ctime catches tamper, kills pid2, refuses cached authority!
	activeV2, ok := packages.ResolveActive("api")
	if !ok || activeV2 == nil || activeV2.Worker.Path == "" {
		t.Fatal("expected active v2 worker before tamper")
	}
	exePath := activeV2.Worker.Path
	origExeInfo, err := os.Lstat(exePath)
	if err != nil {
		t.Fatal(err)
	}
	origExeBytes, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatal(err)
	}
	forgedExe := append([]byte(nil), origExeBytes...)
	forgedExe[len(forgedExe)-1] ^= 0x33
	time.Sleep(2 * time.Millisecond)
	if err := os.WriteFile(exePath, forgedExe, origExeInfo.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(exePath, origExeInfo.ModTime(), origExeInfo.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := workers.openAPIExporter(context.Background(), col, reqs); err == nil {
		t.Fatal("expected same-size + mtime-forged executable tamper to fail closed")
	}
	if workers.persistent.ActivePID() != 0 || daemonProcessAlive(pid2) {
		t.Fatalf("expected tamper to kill pid2=%d and leave 0 active children", pid2)
	}

	// Restore valid v2 executable, re-spawn, then test symlink swap of active.json -> fails closed.
	if err := os.WriteFile(exePath, origExeBytes, origExeInfo.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if _, err := workers.openAPIExporter(context.Background(), col, reqs); err != nil {
		t.Fatalf("expected recovery after restoring valid executable: %v", err)
	}
	pid3 := workers.persistent.ActivePID()
	if pid3 <= 0 || !daemonProcessAlive(pid3) {
		t.Fatalf("expected live pid3 after recovery, got %d", pid3)
	}
	decoyActive := filepath.Join(t.TempDir(), "decoy-active.json")
	if err := os.WriteFile(decoyActive, updatedActive, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(activePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(decoyActive, activePath); err != nil {
		t.Fatal(err)
	}
	if _, err := workers.openAPIExporter(context.Background(), col, reqs); err == nil {
		t.Fatal("expected symlinked active.json to fail closed")
	}
	if workers.persistent.ActivePID() != 0 || daemonProcessAlive(pid3) {
		t.Fatalf("expected symlinked active.json to kill pid3=%d", pid3)
	}
	_ = os.Remove(activePath)
	if err := os.WriteFile(activePath, updatedActive, 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. Short-TTL idle reap retires live RC7 PID, and tamper during idle is caught before respawn.
	idleSess := newAttestedAPIPersistentSession(packages, lookup, 2*time.Second, 100*time.Millisecond)
	if idleSess == nil {
		t.Fatal("expected short-TTL attested session")
	}
	defer idleSess.Close()
	if _, err := idleSess.OpenAPIExporter()(context.Background(), col, reqs); err != nil {
		t.Fatalf("short-TTL initial export failed: %v", err)
	}
	idlePID := idleSess.ActivePID()
	if idlePID <= 0 || !daemonProcessAlive(idlePID) {
		t.Fatalf("expected live idlePID, got %d", idlePID)
	}
	time.Sleep(220 * time.Millisecond)
	if idleSess.ActivePID() != 0 || daemonProcessAlive(idlePID) {
		t.Fatalf("expected idle reap to stop idlePID=%d", idlePID)
	}
	// Tamper executable while retired -> next call must fail closed BEFORE spawning any child!
	if err := os.WriteFile(exePath, forgedExe, origExeInfo.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if _, err := idleSess.OpenAPIExporter()(context.Background(), col, reqs); err == nil {
		t.Fatal("expected tamper during idle to be rejected before respawn")
	}
	if idleSess.ActivePID() != 0 {
		t.Fatalf("expected 0 active children after idle tamper rejection, got %d", idleSess.ActivePID())
	}
}
