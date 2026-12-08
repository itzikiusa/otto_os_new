package apiclienthttp

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
)

const rc7PinnedVersionDir = "/private/tmp/otto-agy-wails-api-queue/api-rc7-effect-loop-repack/generated/active/api/versions/v0.9.6-rc.7"

func newFakePersistentProcess(handler func(line string) (string, bool)) *liveWorkerProcess {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer outW.Close()
		sc := bufio.NewScanner(inR)
		sc.Buffer(make([]byte, 4096), maxPersistentWorkerFrameBytes)
		for sc.Scan() {
			reply, ok := handler(sc.Text())
			if !ok {
				return
			}
			if _, err := io.WriteString(outW, reply); err != nil {
				return
			}
		}
	}()
	return &liveWorkerProcess{
		stdin:    inW,
		stdout:   outR,
		reader:   bufio.NewReaderSize(outR, 4096),
		waitDone: done,
	}
}

func requireRC7WorkerDir(t *testing.T) string {
	t.Helper()
	if st, err := os.Stat(filepath.Join(rc7PinnedVersionDir, "otto-plugin.json")); err != nil || !st.Mode().IsRegular() {
		t.Skipf("pinned RC7 package dir unavailable at %s: %v", rc7PinnedVersionDir, err)
	}
	return rc7PinnedVersionDir
}

func copyRC7VersionDirToTemp(t *testing.T, srcDir string) (string, string) {
	t.Helper()
	dst := t.TempDir()
	rawManifest, err := os.ReadFile(filepath.Join(srcDir, "otto-plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m pluginManifestV1
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		t.Fatal(err)
	}
	rawBin, err := os.ReadFile(filepath.Join(srcDir, m.Executable.File))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "otto-plugin.json"), rawManifest, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, m.Executable.File), rawBin, 0o700); err != nil {
		t.Fatal(err)
	}
	return dst, m.Executable.File
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func sampleProcessRSSKB(pid int) int {
	out, err := exec.Command("/bin/ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

func TestPersistentPackageWorkerSessionConcurrencySerializationAndNoInterleaving(t *testing.T) {
	var spawns atomic.Int32
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32

	sess := NewPersistentPackageWorkerSession(t.TempDir(), 2*time.Second, 5*time.Second)
	defer sess.Close()
	sess.spawnForTest = func(_, _ fileFingerprint) (*liveWorkerProcess, error) {
		spawns.Add(1)
		return newFakePersistentProcess(func(line string) (string, bool) {
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(2 * time.Millisecond)
			inFlight.Add(-1)
			return line + "\n", true
		}), nil
	}

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			want := fmt.Sprintf(`{"version":1,"input":{"seq":%d}}`, id)
			got, err := sess.Exchange(context.Background(), []byte(want+"\n"))
			if err != nil {
				errs <- fmt.Errorf("worker %d: %w", id, err)
				return
			}
			if strings.TrimSpace(string(got)) != want {
				errs <- fmt.Errorf("worker %d interleaved: got %q want %q", id, string(got), want)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if spawns.Load() != 1 {
		t.Fatalf("expected exactly 1 spawn across %d concurrent calls, got %d", workers, spawns.Load())
	}
	if maxInFlight.Load() != 1 {
		t.Fatalf("expected strict serialization (maxInFlight=1), got %d", maxInFlight.Load())
	}
}

func TestPersistentPackageWorkerSessionQueueCancellationDoesNotPoisonHealthyWorker(t *testing.T) {
	var spawns atomic.Int32
	startedFirst := make(chan struct{})
	releaseFirst := make(chan struct{})

	sess := NewPersistentPackageWorkerSession(t.TempDir(), 2*time.Second, 5*time.Second)
	defer sess.Close()
	sess.spawnForTest = func(_, _ fileFingerprint) (*liveWorkerProcess, error) {
		spawns.Add(1)
		return newFakePersistentProcess(func(line string) (string, bool) {
			if strings.Contains(line, `"first"`) {
				close(startedFirst)
				<-releaseFirst
			}
			return line + "\n", true
		}), nil
	}

	firstDone := make(chan error, 1)
	go func() {
		got, err := sess.Exchange(context.Background(), []byte(`{"version":1,"input":{"id":"first"}}`+"\n"))
		if err == nil && !strings.Contains(string(got), `"first"`) {
			err = fmt.Errorf("unexpected first reply: %q", string(got))
		}
		firstDone <- err
	}()
	<-startedFirst

	// Second caller queues behind first and cancels BEFORE first finishes.
	qCtx, qCancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer qCancel()
	if _, err := sess.Exchange(qCtx, []byte(`{"version":1,"input":{"id":"queued"}}`+"\n")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected queued caller deadline exceeded, got %v", err)
	}

	// Release first caller and verify third caller STILL reuses the exact same healthy worker!
	close(releaseFirst)
	if err := <-firstDone; err != nil {
		t.Fatalf("first caller failed after queued cancel: %v", err)
	}
	got, err := sess.Exchange(context.Background(), []byte(`{"version":1,"input":{"id":"third"}}`+"\n"))
	if err != nil || !strings.Contains(string(got), `"third"`) {
		t.Fatalf("third caller failed: %q err=%v", string(got), err)
	}
	if spawns.Load() != 1 {
		t.Fatalf("queued cancellation should not tear down healthy worker; spawns=%d", spawns.Load())
	}
}

func TestPersistentPackageWorkerSessionDesyncTimeoutOversizeAndIdleReap(t *testing.T) {
	var spawns atomic.Int32
	sess := NewPersistentPackageWorkerSession(t.TempDir(), 180*time.Millisecond, 60*time.Millisecond)
	defer sess.Close()
	sess.spawnForTest = func(_, _ fileFingerprint) (*liveWorkerProcess, error) {
		spawns.Add(1)
		return newFakePersistentProcess(func(line string) (string, bool) {
			switch {
			case strings.Contains(line, `"slow"`):
				time.Sleep(450 * time.Millisecond)
				return "", false
			case strings.Contains(line, `"oversize"`):
				return strings.Repeat("a", maxPersistentWorkerFrameBytes+16) + "\n", true
			case strings.Contains(line, `"eof"`):
				return "", false
			default:
				return `{"version":1,"output":{"ok":true}}` + "\n", true
			}
		}), nil
	}

	// 1. Timeout tears down and respawns cleanly (no pipe desync).
	if _, err := sess.Exchange(context.Background(), []byte(`{"version":1,"input":{"slow":true}}`+"\n")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	if _, err := sess.Exchange(context.Background(), []byte(`{"version":1,"input":{"ok":1}}`+"\n")); err != nil {
		t.Fatalf("respawn after timeout failed: %v", err)
	}

	// 2. Oversized reply tears down and respawns cleanly.
	if _, err := sess.Exchange(context.Background(), []byte(`{"version":1,"input":{"oversize":true}}`+"\n")); !errors.Is(err, errPersistentWorkerOversized) {
		t.Fatalf("expected oversized error, got %v", err)
	}
	if _, err := sess.Exchange(context.Background(), []byte(`{"version":1,"input":{"ok":2}}`+"\n")); err != nil {
		t.Fatalf("respawn after oversize failed: %v", err)
	}

	// 3. Mid-stream EOF desync tears down and respawns cleanly.
	if _, err := sess.Exchange(context.Background(), []byte(`{"version":1,"input":{"eof":true}}`+"\n")); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF on broken worker, got %v", err)
	}
	if _, err := sess.Exchange(context.Background(), []byte(`{"version":1,"input":{"ok":3}}`+"\n")); err != nil {
		t.Fatalf("respawn after EOF failed: %v", err)
	}

	// 4. Reject embedded newline framing injection before touching worker.
	if _, err := sess.Exchange(context.Background(), []byte("{\"version\":1}\n{\"version\":1}\n")); !errors.Is(err, errPersistentWorkerFrame) {
		t.Fatalf("expected frame error on multi-line input, got %v", err)
	}

	// 5. Idle TTL reaps child and next call lazily respawns.
	time.Sleep(140 * time.Millisecond)
	if _, err := sess.Exchange(context.Background(), []byte(`{"version":1,"input":{"ok":4}}`+"\n")); err != nil {
		t.Fatalf("exchange after idle reap failed: %v", err)
	}
	if spawns.Load() != 5 {
		t.Fatalf("expected 5 spawns (initial + timeout + oversize + eof + idle reap), got %d", spawns.Load())
	}
}

func TestPersistentPackageWorkerSessionNoSecretCrossingAndDefaultFallback(t *testing.T) {
	if s := NewToggledPersistentPackageWorkerSession(false, t.TempDir(), time.Second, time.Second); s != nil {
		s.Close()
		t.Fatal("default-OFF persistent toggle must return nil")
	}

	var seenFrames []string
	var mu sync.Mutex
	sess := NewPersistentPackageWorkerSession(t.TempDir(), time.Second, 5*time.Second)
	defer sess.Close()
	sess.spawnForTest = func(_, _ fileFingerprint) (*liveWorkerProcess, error) {
		return newFakePersistentProcess(func(line string) (string, bool) {
			mu.Lock()
			seenFrames = append(seenFrames, line)
			mu.Unlock()
			return `{"version":1,"output":{"openapi":"3.0.3","info":{"title":"SecretCol","version":"1.0.0"},"paths":{}}}` + "\n", true
		}), nil
	}

	// 1. OpenAPI strips Authorization/X-Api-Key/Cookie/Auth/scripts before crossing wire.
	const authSecret = "TOP_SECRET_BASIC_999"
	const headerSecret = "TOP_SECRET_API_KEY_888"
	const scriptSecret = "TOP_SECRET_SCRIPT_777"
	exporter := sess.OpenAPIExporter()
	if _, err := exporter(context.Background(), apiclient.Collection{Name: "SecretCol"}, []apiclient.Request{{
		Name:   "Get",
		Method: "GET",
		URL:    "https://api.example.invalid/v1/orders",
		Auth:   map[string]any{"type": "basic", "username": "u", "password": authSecret},
		Headers: []any{
			map[string]any{"key": "Authorization", "value": "Bearer " + headerSecret, "enabled": true},
			map[string]any{"key": "X-Api-Key", "value": headerSecret, "enabled": true},
			map[string]any{"key": "Accept", "value": "application/json", "enabled": true},
		},
		Extras: map[string]any{"pre_script": scriptSecret, "docs_md": "safe docs"},
	}}); err != nil {
		t.Fatalf("OpenAPI export failed: %v", err)
	}

	// 2. Automation step with sensitive header assertion falls back without crossing wire.
	eval := sess.AutomationStepEvaluator()
	status200 := uint16(200)
	if res, err := eval(context.Background(), map[string]any{
		"assertions": []any{map[string]any{"kind": "header", "path": "authorization", "op": "contains", "value": "Bearer"}},
	}, apiclient.StepOutcome{
		Status:  &status200,
		Headers: []any{map[string]any{"key": "authorization", "value": "Bearer " + headerSecret}},
	}); err == nil || res != nil {
		t.Fatalf("expected sensitive automation step to decline worker for host fallback, got res=%+v err=%v", res, err)
	}

	// 3. Credential-bearing curl command declines worker for native host fallback.
	importer := sess.CurlImporter()
	if _, err := importer(context.Background(), "curl -u alice:"+authSecret+" https://api.example.invalid/v1"); err == nil {
		t.Fatal("expected credential-bearing curl to decline worker")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seenFrames) != 1 {
		t.Fatalf("expected only safe OpenAPI frame to cross worker pipe, saw %d", len(seenFrames))
	}
	for _, secret := range []string{authSecret, headerSecret, scriptSecret} {
		if strings.Contains(seenFrames[0], secret) {
			t.Fatalf("secret %q crossed worker stdin frame: %s", secret, seenFrames[0])
		}
	}
}

func TestPersistentPackageWorkerSessionActualRC7ActiveChildReplacementTamperIdleAndClose(t *testing.T) {
	rc7Dir := requireRC7WorkerDir(t)

	// Part A: Live exact RC7 (8cab78ba) — single persistent child PID across mixed OpenAPI,
	// automation-step, and curl-import ops, byte-identical OpenAPI vs native, live RSS, clean Close().
	sess := NewPersistentPackageWorkerSession(rc7Dir, 2*time.Second, 5*time.Second)
	defer sess.Close()

	col := apiclient.Collection{Name: "RC7 Persistent Parity"}
	reqs := []apiclient.Request{{
		Name:     "List Orders",
		Method:   "GET",
		URL:      "https://api.example.invalid/v1/orders",
		Headers:  []any{map[string]any{"key": "accept", "value": "application/json", "enabled": true}},
		BodyMode: "none",
	}}
	nativeOA := apiclient.CollectionToOpenAPI(col, reqs)
	workerOA, err := sess.OpenAPIExporter()(context.Background(), col, reqs)
	if err != nil {
		t.Fatalf("RC7 persistent OpenAPI failed: %v", err)
	}
	nativeJSON, _ := json.Marshal(nativeOA)
	workerJSON, _ := json.Marshal(workerOA)
	if sha256.Sum256(nativeJSON) != sha256.Sum256(workerJSON) {
		t.Fatalf("RC7 OpenAPI diverged from native: got=%s want=%s", workerJSON, nativeJSON)
	}

	pid1 := sess.ActivePID()
	if pid1 <= 0 || !processAlive(pid1) {
		t.Fatalf("expected live RC7 worker child PID after first call, got %d", pid1)
	}

	// Same PID handles automation-step + curl-import + concurrent OpenAPI calls!
	status200 := uint16(200)
	stepRes, err := sess.AutomationStepEvaluator()(context.Background(), map[string]any{
		"assertions": []any{map[string]any{"kind": "status", "op": "eq", "value": 200}},
		"extract":    []any{map[string]any{"var": "order_id", "path": "id"}},
	}, apiclient.StepOutcome{
		Status:     &status200,
		DurationMS: 3,
		Body:       map[string]any{"id": "ord-rc7-1"},
		BodyText:   `{"id":"ord-rc7-1"}`,
		Headers:    []any{map[string]any{"key": "content-type", "value": "application/json"}},
	})
	if err != nil || !stepRes.Passed || stepRes.Updates["order_id"] != "ord-rc7-1" {
		t.Fatalf("RC7 persistent automation-step failed: res=%+v err=%v", stepRes, err)
	}
	if got := sess.ActivePID(); got != pid1 {
		t.Fatalf("expected same RC7 PID %d across automation-step, got %d", pid1, got)
	}

	parsedCurl, err := sess.CurlImporter()(context.Background(), "curl -X POST https://api.example.invalid/v1/orders -H 'Content-Type: application/json' -d '{\"sku\":\"a\"}'")
	if err != nil || parsedCurl.Method != "POST" {
		t.Fatalf("RC7 persistent curl-import failed: %+v err=%v", parsedCurl, err)
	}
	if got := sess.ActivePID(); got != pid1 {
		t.Fatalf("expected same RC7 PID %d across curl-import, got %d", pid1, got)
	}

	rssKB := sampleProcessRSSKB(pid1)
	t.Logf("RC7_ACTIVE_CHILD_EVIDENCE pid=%d rss_kb=%d frame_cap_bytes=%d max_children=1", pid1, rssKB, maxPersistentWorkerFrameBytes)

	// Close() cleanly terminates & reaps the exact RC7 child PID and rejects subsequent calls.
	if err := sess.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if sess.ActivePID() != 0 {
		t.Fatalf("expected ActivePID()==0 after Close, got %d", sess.ActivePID())
	}
	if processAlive(pid1) {
		t.Fatalf("RC7 child PID %d remained alive after Close()", pid1)
	}
	if _, err := sess.Exchange(context.Background(), []byte(`{"version":1,"input":{}}`+"\n")); !errors.Is(err, errPersistentWorkerClosed) {
		t.Fatalf("expected errPersistentWorkerClosed after Close, got %v", err)
	}

	// Part B: Temp copy of RC7 — verify idle reap, valid binary replacement respawn (pid2 != pid1),
	// tampered binary SHA-256 fail-closed (native fallback), and symlink swap refusal.
	tmpDir, binName := copyRC7VersionDirToTemp(t, rc7Dir)
	sess2 := NewPersistentPackageWorkerSession(tmpDir, 2*time.Second, 120*time.Millisecond)
	defer sess2.Close()

	if _, err := sess2.OpenAPIExporter()(context.Background(), col, reqs); err != nil {
		t.Fatalf("temp RC7 initial call failed: %v", err)
	}
	tmpPID1 := sess2.ActivePID()
	if tmpPID1 <= 0 || !processAlive(tmpPID1) {
		t.Fatalf("expected live temp RC7 PID, got %d", tmpPID1)
	}

	// Wait for idle reap -> real child process exits cleanly (RSS drops to 0).
	time.Sleep(240 * time.Millisecond)
	if sess2.ActivePID() != 0 || processAlive(tmpPID1) {
		t.Fatalf("expected idle reap to terminate temp RC7 PID %d", tmpPID1)
	}

	// Respawn, then simulate valid package upgrade (updated mtime + valid SHA-256) -> must detect & respawn new PID!
	if _, err := sess2.OpenAPIExporter()(context.Background(), col, reqs); err != nil {
		t.Fatalf("temp RC7 respawn after idle failed: %v", err)
	}
	tmpPID2 := sess2.ActivePID()
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(filepath.Join(tmpDir, binName), future, future); err != nil {
		t.Fatal(err)
	}
	if _, err := sess2.OpenAPIExporter()(context.Background(), col, reqs); err != nil {
		t.Fatalf("temp RC7 valid replacement respawn failed: %v", err)
	}
	tmpPID3 := sess2.ActivePID()
	if tmpPID3 <= 0 || tmpPID3 == tmpPID2 || processAlive(tmpPID2) {
		t.Fatalf("expected replacement to tear down pid %d and spawn new pid (got %d)", tmpPID2, tmpPID3)
	}

	// Tamper binary bytes (SHA-256 mismatch) -> must tear down tmpPID3 and fail closed so caller falls back to native!
	binPath := filepath.Join(tmpDir, binName)
	rawBin, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := append(append([]byte(nil), rawBin...), byte(0))
	if err := os.WriteFile(binPath, tampered, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := sess2.OpenAPIExporter()(context.Background(), col, reqs); err == nil {
		t.Fatal("expected tampered worker binary to fail SHA-256 verification")
	}
	if sess2.ActivePID() != 0 || processAlive(tmpPID3) {
		t.Fatalf("expected tampered detection to kill prior PID %d and leave 0 active children", tmpPID3)
	}

	// Symlink swap of otto-plugin.json -> refused fail-closed.
	altManifest := filepath.Join(t.TempDir(), "escaped.json")
	if err := os.WriteFile(altManifest, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(tmpDir, "otto-plugin.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(altManifest, filepath.Join(tmpDir, "otto-plugin.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := sess2.OpenAPIExporter()(context.Background(), col, reqs); err == nil {
		t.Fatal("expected symlink manifest swap to fail closed")
	}
}

func TestPersistentPackageWorkerSessionAttestedGateReuseStaleTamperReplacementConcurrentAndIdle(t *testing.T) {
	if s := NewAttestedPersistentPackageWorkerSession(PersistentWorkerSessionGate{}, time.Second, time.Second); s != nil {
		s.Close()
		t.Fatal("nil VerifyFresh gate must return nil session")
	}

	var (
		editionEnabled atomic.Bool
		tampered       atomic.Bool
		generation     atomic.Int32
		verifies       atomic.Int32
		rechecks       atomic.Int32
		spawns         atomic.Int32
		procsMu        sync.Mutex
		procs          []*liveWorkerProcess
	)
	aliveCount := func() int {
		procsMu.Lock()
		defer procsMu.Unlock()
		n := 0
		for _, p := range procs {
			if p.alive() {
				n++
			}
		}
		return n
	}
	editionEnabled.Store(true)
	generation.Store(1)

	gate := PersistentWorkerSessionGate{
		EditionEnabled: func() bool {
			return editionEnabled.Load()
		},
		VerifyFresh: func() (PersistentWorkerAttestation, bool) {
			verifies.Add(1)
			if tampered.Load() {
				return PersistentWorkerAttestation{}, false
			}
			gen := generation.Load()
			return PersistentWorkerAttestation{
				VersionDir: fmt.Sprintf("/synthetic/api/versions/v0.9.6-rc.%d", gen),
				Executable: fmt.Sprintf("/synthetic/api/versions/v0.9.6-rc.%d/otto-plugin-api", gen),
				Recheck: func() bool {
					rechecks.Add(1)
					return !tampered.Load() && generation.Load() == gen
				},
			}, true
		},
	}

	sess := NewAttestedPersistentPackageWorkerSession(gate, 2*time.Second, 70*time.Millisecond)
	if sess == nil {
		t.Fatal("expected attested session")
	}
	defer sess.Close()
	sess.spawnForTest = func(_, binFP fileFingerprint) (*liveWorkerProcess, error) {
		spawnID := spawns.Add(1)
		proc := newFakePersistentProcess(func(line string) (string, bool) {
			return fmt.Sprintf(`{"spawn":%d,"bin":%q,"echo":%s}`+"\n", spawnID, binFP.canonPath, strings.TrimSpace(line)), true
		})
		procsMu.Lock()
		procs = append(procs, proc)
		procsMu.Unlock()
		return proc, nil
	}

	// 1. Cold spawn runs VerifyFresh once; subsequent warm calls reuse child with ZERO extra VerifyFresh.
	for i := 0; i < 6; i++ {
		got, err := sess.Exchange(context.Background(), []byte(fmt.Sprintf(`{"seq":%d}`+"\n", i)))
		if err != nil {
			t.Fatalf("warm call %d failed: %v", i, err)
		}
		if !strings.Contains(string(got), `"spawn":1`) {
			t.Fatalf("expected spawn 1 on call %d, got %s", i, string(got))
		}
	}
	if verifies.Load() != 1 || spawns.Load() != 1 {
		t.Fatalf("expected 1 VerifyFresh + 1 spawn across 6 warm calls, got verifies=%d spawns=%d", verifies.Load(), spawns.Load())
	}
	if rechecks.Load() < 6 {
		t.Fatalf("expected Recheck on every call, got %d", rechecks.Load())
	}

	// 2. Tamper invalidates live attestation -> kills live child, calls VerifyFresh (fails), never falls back to cached authority!
	tampered.Store(true)
	if _, err := sess.Exchange(context.Background(), []byte(`{"tamper":1}`+"\n")); err == nil {
		t.Fatal("expected tampered attestation to fail closed")
	}
	if live := aliveCount(); live != 0 {
		t.Fatalf("expected live child to be killed on tamper, live=%d", live)
	}
	if verifies.Load() != 2 || spawns.Load() != 1 {
		t.Fatalf("expected failed VerifyFresh without spawn on tamper, verifies=%d spawns=%d", verifies.Load(), spawns.Load())
	}

	// 3. Recovery + valid replacement (generation bump) -> re-verifies bytes and spawns new child.
	tampered.Store(false)
	if got, err := sess.Exchange(context.Background(), []byte(`{"recover":1}`+"\n")); err != nil || !strings.Contains(string(got), `"spawn":2`) {
		t.Fatalf("expected fresh spawn 2 after recovery, got %q err=%v", string(got), err)
	}
	generation.Store(2)
	if got, err := sess.Exchange(context.Background(), []byte(`{"upgrade":1}`+"\n")); err != nil || !strings.Contains(string(got), `"spawn":3`) || !strings.Contains(string(got), "v0.9.6-rc.2") {
		t.Fatalf("expected upgrade to spawn 3 on rc.2, got %q err=%v", string(got), err)
	}
	if live := aliveCount(); live != 1 {
		t.Fatalf("expected exactly 1 live child after upgrade, got %d", live)
	}

	// 4. Idle reap retires child; tamper introduced while idle is caught BEFORE spawning!
	time.Sleep(150 * time.Millisecond)
	if live := aliveCount(); live != 0 {
		t.Fatalf("expected idle reap to stop live child, live=%d", live)
	}
	spawnsBeforeIdleTamper := spawns.Load()
	verifiesBeforeIdleTamper := verifies.Load()
	tampered.Store(true)
	if _, err := sess.Exchange(context.Background(), []byte(`{"idle_tamper":1}`+"\n")); err == nil {
		t.Fatal("expected tamper during idle to be rejected before spawning")
	}
	if verifies.Load() != verifiesBeforeIdleTamper+1 || spawns.Load() != spawnsBeforeIdleTamper {
		t.Fatalf("expected VerifyFresh without spawn after idle tamper, verifies=%d spawns=%d", verifies.Load(), spawns.Load())
	}
	tampered.Store(false)
	if _, err := sess.Exchange(context.Background(), []byte(`{"post_idle_ok":1}`+"\n")); err != nil {
		t.Fatalf("expected fresh spawn after idle recovery: %v", err)
	}
	if spawns.Load() != spawnsBeforeIdleTamper+1 {
		t.Fatalf("expected 1 fresh spawn after idle recovery, got %d", spawns.Load())
	}

	// 5. Edition disable promptly kills live child without calling VerifyFresh.
	verifiesBeforeDisable := verifies.Load()
	editionEnabled.Store(false)
	if _, err := sess.Exchange(context.Background(), []byte(`{"disabled":1}`+"\n")); err == nil {
		t.Fatal("expected disabled edition to decline")
	}
	if live := aliveCount(); live != 0 || verifies.Load() != verifiesBeforeDisable {
		t.Fatalf("expected prompt teardown without VerifyFresh on edition disable, live=%d verifies=%d", live, verifies.Load())
	}
	editionEnabled.Store(true)

	// 6. Concurrent 8-goroutine burst during live generation switch -> zero interleaving, zero leaked children.
	const callers = 8
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if id == callers/2 {
				generation.Store(3)
			}
			want := fmt.Sprintf(`{"concurrent":%d}`, id)
			got, err := sess.Exchange(context.Background(), []byte(want+"\n"))
			if err != nil {
				errs <- fmt.Errorf("caller %d: %w", id, err)
				return
			}
			if !strings.Contains(string(got), want) {
				errs <- fmt.Errorf("caller %d interleaved reply: %s", id, string(got))
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if live := aliveCount(); live != 1 {
		t.Fatalf("expected at most 1 live child after concurrent burst + switch, got %d", live)
	}
}

func TestPersistentPackageWorkerSessionStandaloneSameSizeMtimeForgedTamperCaughtByCtime(t *testing.T) {
	rc7Dir := requireRC7WorkerDir(t)
	tmpDir, binName := copyRC7VersionDirToTemp(t, rc7Dir)
	sess := NewPersistentPackageWorkerSession(tmpDir, 2*time.Second, 5*time.Second)
	defer sess.Close()

	col := apiclient.Collection{Name: "Ctime Tamper"}
	reqs := []apiclient.Request{{Name: "Ping", Method: "GET", URL: "https://api.example.invalid/ping"}}
	if _, err := sess.OpenAPIExporter()(context.Background(), col, reqs); err != nil {
		t.Fatalf("initial RC7 export failed: %v", err)
	}
	pid1 := sess.ActivePID()
	if pid1 <= 0 || !processAlive(pid1) {
		t.Fatalf("expected live RC7 PID, got %d", pid1)
	}

	// Overwrite binary with SAME size and restore original mtime via Chtimes -> ctime must catch tamper!
	binPath := filepath.Join(tmpDir, binName)
	origInfo, err := os.Lstat(binPath)
	if err != nil {
		t.Fatal(err)
	}
	origBytes, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	forged := append([]byte(nil), origBytes...)
	forged[len(forged)-1] ^= 0x5A
	time.Sleep(2 * time.Millisecond)
	if err := os.WriteFile(binPath, forged, origInfo.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(binPath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}

	if _, err := sess.OpenAPIExporter()(context.Background(), col, reqs); err == nil {
		t.Fatal("expected same-size + mtime-forged executable tamper to be caught via ctime and fail SHA-256")
	}
	if sess.ActivePID() != 0 || processAlive(pid1) {
		t.Fatalf("expected ctime tamper detection to tear down pid %d and leave 0 active children", pid1)
	}
}
