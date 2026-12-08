//go:build !connectors_redis_only

package daemon

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/mongodb"
	"otto/internal/dbdrivers/mongoworker"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type mountedMongoWorkerPipe struct {
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	done    chan struct{}
}

func (p *mountedMongoWorkerPipe) Stdin() io.WriteCloser { return p.stdinW }
func (p *mountedMongoWorkerPipe) Stdout() io.ReadCloser { return p.stdoutR }
func (p *mountedMongoWorkerPipe) Kill() error           { return p.stdinW.Close() }
func (p *mountedMongoWorkerPipe) Wait() error           { <-p.done; return nil }

func seedSignedConnectorsMongoWorkerPackage(t *testing.T, pluginRoot, version string, binData []byte) (string, string) {
	t.Helper()
	asset := fmt.Sprintf("otto-plugin-connectors-%s-%s", runtime.GOOS, runtime.GOARCH)
	verDir := filepath.Join(pluginRoot, "connectors", "versions", version)
	if err := os.MkdirAll(filepath.Join(verDir, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(verDir, asset)
	if err := os.WriteFile(binPath, binData, 0o755); err != nil {
		t.Fatal(err)
	}
	binSum := sha256.Sum256(binData)
	binHex := hex.EncodeToString(binSum[:])
	uiData := []byte(`{"entry":"connectors.mjs"}`)
	if err := os.WriteFile(filepath.Join(verDir, "ui", "manifest.json"), uiData, 0o644); err != nil {
		t.Fatal(err)
	}
	uiSum := sha256.Sum256(uiData)
	manifestRaw, _ := json.Marshal(map[string]any{
		"schema":          1,
		"plugin":          "connectors",
		"version":         version,
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"host_abi":        1,
		"worker_protocol": 1,
		"executable":      map[string]any{"file": asset, "sha256": binHex},
		"ui":              map[string]any{"manifest": "ui/manifest.json", "sha256": hex.EncodeToString(uiSum[:])},
	})
	if err := os.WriteFile(filepath.Join(verDir, "otto-plugin.json"), manifestRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	manifestSum := sha256.Sum256(manifestRaw)
	archiveSum := sha256.Sum256([]byte("connectors-mongo-archive-fixture"))
	activeRaw, _ := json.Marshal(map[string]any{
		"version": version,
		"asset":   asset,
		"sha256":  binHex,
		"package": map[string]any{
			"manifest":       "otto-plugin.json",
			"sha256":         hex.EncodeToString(manifestSum[:]),
			"archive_sha256": hex.EncodeToString(archiveSum[:]),
		},
	})
	if err := os.WriteFile(filepath.Join(pluginRoot, "connectors", "active.json"), activeRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	return binPath, binHex
}

// TestResolveInstalledConnectorsMongoWorkerAttestedPackage verifies fail-closed
// attested selection via verifiedActiveFirstPartyVersion (missing, ui_only, and
// post-install tampered binaries all fail closed with core.Invalid).
func TestResolveInstalledConnectorsMongoWorkerAttestedPackage(t *testing.T) {
	t.Parallel()
	pluginRoot := t.TempDir()
	dataDir := t.TempDir()
	base := mongodb.New(nil)

	// 1. Missing active package fails closed when OTTO_CONNECTORS_MONGODB_READ_RUNTIME=1.
	if _, _, ok := resolveInstalledConnectorsMongoWorker(pluginRoot); ok {
		t.Fatal("expected uninstalled plugin root to fail closed")
	}
	_, _, err := wrapMongoReadWorker(dataDir, base, BootOptions{
		Environment: []string{
			"OTTO_FIRST_PARTY_PLUGIN_DIR=" + pluginRoot,
			"OTTO_CONNECTORS_MONGODB_READ_RUNTIME=1",
		},
	})
	var ce core.Error
	if !errors.As(err, &ce) || ce.Kind != core.Invalid {
		t.Fatalf("expected core.Invalid when active connectors package is missing, got %v", err)
	}

	// 2. ui_only active package must be rejected for worker execution.
	uiOnlyRoot := t.TempDir()
	uiVer := "v0.9.6-rc.5"
	uiVerDir := filepath.Join(uiOnlyRoot, "connectors", "versions", uiVer)
	if err := os.MkdirAll(filepath.Join(uiVerDir, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	uiManifest := []byte(`{"entry":"connectors.mjs"}`)
	_ = os.WriteFile(filepath.Join(uiVerDir, "ui", "manifest.json"), uiManifest, 0o644)
	uiManSum := sha256.Sum256(uiManifest)
	uiPkgManifest, _ := json.Marshal(map[string]any{
		"schema":   1,
		"kind":     "ui_only",
		"plugin":   "connectors",
		"version":  uiVer,
		"host_abi": 1,
		"ui":       map[string]any{"manifest": "ui/manifest.json", "sha256": hex.EncodeToString(uiManSum[:])},
	})
	_ = os.WriteFile(filepath.Join(uiVerDir, "otto-plugin.json"), uiPkgManifest, 0o644)
	uiPkgSum := sha256.Sum256(uiPkgManifest)
	zeroHex := strings.Repeat("a", 64)
	uiActive, _ := json.Marshal(map[string]any{
		"kind":    "ui_only",
		"version": uiVer,
		"package": map[string]any{"manifest": "otto-plugin.json", "sha256": hex.EncodeToString(uiPkgSum[:]), "archive_sha256": zeroHex},
		"source":  map[string]any{"tag": expectedUIOnlySourceTag(uiVer), "commit": strings.Repeat("b", 40), "ui_archive_sha256": zeroHex},
	})
	_ = os.WriteFile(filepath.Join(uiOnlyRoot, "connectors", "active.json"), uiActive, 0o644)
	if _, _, ok := resolveInstalledConnectorsMongoWorker(uiOnlyRoot); ok {
		t.Fatal("ui_only connectors package must be rejected for MongoDB worker runtime")
	}

	// 3. Valid signed active connectors package resolves canonical path & attested SHA-256.
	binPath, binHex := seedSignedConnectorsMongoWorkerPackage(t, pluginRoot, "v0.9.6-rc.6", []byte("#!/bin/sh\nexit 0\n"))
	gotPath, gotSHA, ok := resolveInstalledConnectorsMongoWorker(pluginRoot)
	if !ok {
		t.Fatal("expected verified signed active connectors worker package to resolve")
	}
	canonWant, _ := filepath.EvalSymlinks(binPath)
	if gotPath != canonWant || gotSHA != binHex {
		t.Fatalf("unexpected resolved worker: path=%q want=%q sha=%q want=%q", gotPath, canonWant, gotSHA, binHex)
	}
	drv, closeFn, err := wrapMongoReadWorker(dataDir, base, BootOptions{
		Environment: []string{
			"OTTO_FIRST_PARTY_PLUGIN_DIR=" + pluginRoot,
			"OTTO_CONNECTORS_MONGODB_READ_RUNTIME=1",
		},
	})
	if err != nil || drv == nil || closeFn == nil {
		t.Fatalf("expected attested wrapMongoReadWorker success, got driver=%t close=%t err=%v", drv != nil, closeFn != nil, err)
	}
	_ = closeFn()

	// 4. Tampering with the executable invalidates verifiedActiveFirstPartyVersion and fails closed.
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := resolveInstalledConnectorsMongoWorker(pluginRoot); ok {
		t.Fatal("tampered installed connectors worker binary must be rejected")
	}
	if _, _, err := wrapMongoReadWorker(dataDir, base, BootOptions{
		Environment: []string{
			"OTTO_FIRST_PARTY_PLUGIN_DIR=" + pluginRoot,
			"OTTO_CONNECTORS_MONGODB_READ_RUNTIME=1",
		},
	}); !errors.As(err, &ce) || ce.Kind != core.Invalid {
		t.Fatalf("expected core.Invalid for tampered worker binary, got %v", err)
	}
}

// TestIntegratedConnectorsInstalledMongoReadWorkerAuthParityAndProfilePreservation
// mounts the real daemon with a mocked local --mongo-driver NDJSON protocol AND
// a local loopback synthetic MongoDB peer (zero external MongoDB) to prove causally:
//  1. Denied callers (401 anonymous, 404 ungranted viewer, 403 out-of-scope db:restricted,
//     403 read_only write refusal) fail closed BEFORE spawning the worker (spawns == 0).
//  2. Saved MongoDB read (/db/query Page 1 + cursor Page 2) and MCP read (/db/mcp-query)
//     delegate through 1 lazily-spawned worker with host-resolved secret ONLY on stdin,
//     matching prior-engine parity while leaving the loopback peer untouched (findHits == 0).
//  3. Causal supports=false fallback (multi-statement read) falls back cleanly to the host
//     driver against the local loopback peer without incrementing worker run calls.
//  4. Live POST /db/cancel drives worker query_cancel for the exact operation_id.
//  5. Live policy revocation blocks follow-up viewer calls with 0 extra worker calls.
//  6. Remembered MongoDB SQLite profile remains byte-identically unmutated.
func TestIntegratedConnectorsInstalledMongoReadWorkerAuthParityAndProfilePreservation(t *testing.T) {
	t.Parallel()
	const mongoSecret = "mongo-worker-secret-287"
	const bidiColl = "orders_הזמנות"
	const secondColl = "events_אירועים"

	peer := startSyntheticMongoPeer(t, bidiColl, secondColl)

	var spawns atomic.Int32
	var workerCalls atomic.Int32
	var workerRuns atomic.Int32
	var holdNextRun atomic.Bool
	var canceledOp atomic.Uint64
	heldStarted := make(chan struct{})
	cancelSeen := make(chan struct{})
	var startOnce, cancelOnce sync.Once
	var mu sync.Mutex
	var stdinSecrets []string

	starter := func(_ string) (mongoworker.Process, error) {
		spawns.Add(1)
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer outW.Close()
			var wmu sync.Mutex
			send := func(id uint64, out any, werr map[string]string) {
				msg := map[string]any{"version": 1, "id": id}
				if werr != nil {
					msg["error"] = werr
				} else {
					msg["output"] = out
				}
				raw, _ := json.Marshal(msg)
				wmu.Lock()
				_, _ = outW.Write(append(raw, '\n'))
				wmu.Unlock()
			}
			var wg sync.WaitGroup
			defer wg.Wait()
			scanner := bufio.NewScanner(inR)
			scanner.Buffer(make([]byte, 4096), 16*1024*1024)
			for scanner.Scan() {
				var req struct {
					Version     int                 `json:"version"`
					ID          uint64              `json:"id"`
					Operation   string              `json:"operation"`
					OperationID uint64              `json:"operation_id"`
					Query       *model.QueryRequest `json:"query"`
					Config      *struct {
						Password *string `json:"password"`
					} `json:"config"`
				}
				if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
					return
				}
				if req.Operation == "cancel" {
					continue
				}
				workerCalls.Add(1)
				if req.Config != nil && req.Config.Password != nil {
					mu.Lock()
					stdinSecrets = append(stdinSecrets, *req.Config.Password)
					mu.Unlock()
				}
				switch req.Operation {
				case "supports":
					supported := req.Query != nil && !strings.Contains(req.Query.Statement, ";")
					send(req.ID, supported, nil)
				case "query_cancel":
					canceledOp.Store(req.OperationID)
					cancelOnce.Do(func() { close(cancelSeen) })
					send(req.ID, true, nil)
				case "run":
					workerRuns.Add(1)
					if holdNextRun.CompareAndSwap(true, false) {
						id := req.ID
						wg.Add(1)
						go func() {
							defer wg.Done()
							startOnce.Do(func() { close(heldStarted) })
							select {
							case <-cancelSeen:
							case <-time.After(4 * time.Second):
							}
							send(id, nil, map[string]string{"code": "upstream", "detail": "operation was interrupted"})
						}()
					} else if req.Query != nil && req.Query.Cursor != nil {
						send(req.ID, model.QueryResult{
							Columns:   []model.Column{{Name: "_id"}, {Name: "status"}, {Name: "label"}},
							Rows:      [][]any{{3, "open", "שלום-gamma"}},
							Truncated: false,
						}, nil)
					} else {
						lim := uint64(2)
						var cur any = "cursor-page-2"
						send(req.ID, model.QueryResult{
							Columns:     []model.Column{{Name: "_id"}, {Name: "status"}, {Name: "label"}},
							Rows:        [][]any{{1, "open", "alpha"}, {2, "open", "שלום-beta"}},
							Truncated:   true,
							AutoLimited: &lim,
							NextCursor:  &cur,
						}, nil)
					}
				default:
					send(req.ID, nil, map[string]string{"code": "invalid", "detail": "unexpected operation: " + req.Operation})
				}
			}
		}()
		return &mountedMongoWorkerPipe{stdinW: inW, stdoutR: outR, done: done}, nil
	}

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.mongoWorkerStart = starter
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "c287-root", true)
	viewer, viewerToken := seedAccount(t, f, "c287-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Installed Mongo Read Worker 287", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	createMongo := fmt.Sprintf(`{"name":"Saved Mongo 287","kind":"mongodb","params":{"conn_string":"mongodb://127.0.0.1:%d/shop"},"secret":%q,"environment":"prod","read_only":true}`, peer.server.Port(), mongoSecret)
	wM := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createMongo, rootToken, nil)
	status(t, wM, 200)
	if strings.Contains(wM.Body.String(), mongoSecret) {
		t.Fatal("create connection response leaked MongoDB secret")
	}
	var savedMongo connectionsrepo.Connection
	if err := json.Unmarshal(wM.Body.Bytes(), &savedMongo); err != nil {
		t.Fatal(err)
	}

	wBefore := call(t, handler, "GET", "/api/v1/workspaces/"+ws.ID+"/connections", "", rootToken, nil)
	status(t, wBefore, 200)
	beforeListJSON := wBefore.Body.String()

	base := "/api/v1/connections/" + savedMongo.ID + "/db/"
	findStmt := fmt.Sprintf(`{"collection":%q,"op":"find","filter":{"status":"open"}}`, bidiColl)
	readBody, _ := json.Marshal(map[string]any{
		"statement": findStmt,
		"node":      "db:shop",
		"max_rows":  2,
		"read_only": true,
	})

	// 1. Denied callers & read_only writes fail closed BEFORE spawning worker (spawns == 0).
	status(t, call(t, handler, "POST", base+"query", string(readBody), "", nil), 401)
	status(t, call(t, handler, "POST", base+"query", string(readBody), viewerToken, nil), 404)

	repo := access.NewResourceAccessRepo(f.store)
	pol, err := repo.GetPolicy(ctx, access.Connection, savedMongo.ID)
	if err != nil {
		t.Fatal(err)
	}
	shopOnly := []string{"shop"}
	pol.Rules = append(pol.Rules,
		access.AccessRule{ID: "m287-disc", SubjectKind: access.SubjectUser, SubjectID: viewer.ID, Effect: access.Allow, Operations: []string{"discover"}},
		access.AccessRule{ID: "m287-shop", SubjectKind: access.SubjectUser, SubjectID: viewer.ID, Effect: access.Allow, Operations: []string{"db_browse", "db_query"}, Children: &shopOnly},
	)
	if _, err := repo.PutPolicy(ctx, pol, pol.Revision, access.AccessActor{RealUserID: root.ID}); err != nil {
		t.Fatal(err)
	}
	restrictedBody, _ := json.Marshal(map[string]any{"statement": findStmt, "node": "db:restricted", "read_only": true})
	status(t, call(t, handler, "POST", base+"query", string(restrictedBody), viewerToken, nil), 403)
	writeBody, _ := json.Marshal(map[string]any{
		"statement": fmt.Sprintf(`{"collection":%q,"op":"insertOne","document":{"x":1}}`, bidiColl),
		"node":      "db:shop",
		"read_only": true,
	})
	status(t, call(t, handler, "POST", base+"query", string(writeBody), viewerToken, nil), 403)
	if spawns.Load() != 0 || peer.connections.Load() != 0 {
		t.Fatalf("denied callers touched worker or peer: spawns=%d peer=%d", spawns.Load(), peer.connections.Load())
	}

	// Ordinary enforced MongoDB security gates (non-root non-owner viewer):
	//   (a) Without db_data (sqlaccess.UnparsedReadRequires(model.Mongodb)), /db/query fails closed
	//       with 403 no_matching_allow and 0 spawns.
	//   (b) Even with db_data granted, MongoDB lacks native privilege introspection (verifyNative ->
	//       defaults.Base.NativeGrants), so non-owner /db/query fails closed with 403 native_scope_required
	//       and 0 spawns while scoped db_browse on db:shop works cleanly.
	wMissingData := call(t, handler, "POST", base+"query", string(readBody), viewerToken, nil)
	status(t, wMissingData, 403)
	if !strings.Contains(wMissingData.Body.String(), "no_matching_allow") {
		t.Fatalf("expected enforced no_matching_allow without db_data, got: %s", wMissingData.Body.String())
	}
	polData, err := repo.GetPolicy(ctx, access.Connection, savedMongo.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range polData.Rules {
		if polData.Rules[i].ID == "m287-shop" {
			polData.Rules[i].Operations = []string{"db_browse", "db_query", "db_data"}
		}
	}
	if _, err := repo.PutPolicy(ctx, polData, polData.Revision, access.AccessActor{RealUserID: root.ID}); err != nil {
		t.Fatal(err)
	}
	wNativeScope := call(t, handler, "POST", base+"query", string(readBody), viewerToken, nil)
	status(t, wNativeScope, 403)
	if !strings.Contains(wNativeScope.Body.String(), "native_scope_required") {
		t.Fatalf("expected enforced native_scope_required for non-owner MongoDB read, got: %s", wNativeScope.Body.String())
	}
	if spawns.Load() != 0 || peer.connections.Load() != 0 {
		t.Fatalf("enforced pre-execution gates touched worker or peer: spawns=%d peer=%d", spawns.Load(), peer.connections.Load())
	}

	// 2. Authorized owner saved MongoDB read Page 1 + keyset Page 2 + /db/mcp-query delegate to
	//    1 lazily-spawned worker with confirmed prior-engine parity and 0 loopback peer find hits.
	wPage1 := call(t, handler, "POST", base+"query", string(readBody), rootToken, nil)
	status(t, wPage1, 200)
	if strings.Contains(wPage1.Body.String(), mongoSecret) {
		t.Fatal("query page 1 response leaked MongoDB secret")
	}
	var got1 struct {
		Rows        [][]any `json:"rows"`
		Truncated   bool    `json:"truncated"`
		AutoLimited *uint64 `json:"auto_limited"`
		NextCursor  any     `json:"next_cursor"`
	}
	if err := json.Unmarshal(wPage1.Body.Bytes(), &got1); err != nil {
		t.Fatal(err)
	}
	if len(got1.Rows) != 2 || !got1.Truncated || got1.AutoLimited == nil || *got1.AutoLimited != 2 || got1.NextCursor == nil || !strings.Contains(wPage1.Body.String(), "שלום-beta") {
		t.Fatalf("MongoDB worker page 1 parity mismatch: %+v raw=%s", got1, wPage1.Body.String())
	}

	page2Body, _ := json.Marshal(map[string]any{
		"statement": findStmt,
		"node":      "db:shop",
		"max_rows":  2,
		"cursor":    got1.NextCursor,
		"read_only": true,
	})
	wPage2 := call(t, handler, "POST", base+"query", string(page2Body), rootToken, nil)
	status(t, wPage2, 200)
	if !strings.Contains(wPage2.Body.String(), "שלום-gamma") {
		t.Fatalf("MongoDB worker page 2 parity mismatch: %s", wPage2.Body.String())
	}

	mcpBody, _ := json.Marshal(map[string]any{"statement": findStmt, "node": "db:shop", "max_rows": 2})
	wMCP := call(t, handler, "POST", base+"mcp-query", string(mcpBody), rootToken, nil)
	status(t, wMCP, 200)
	if spawns.Load() != 1 || workerRuns.Load() != 3 || peer.findPage1Hits.Load() != 0 || peer.findPage2Hits.Load() != 0 {
		t.Fatalf("causal worker routing failed: spawns=%d workerRuns=%d peerP1=%d peerP2=%d", spawns.Load(), workerRuns.Load(), peer.findPage1Hits.Load(), peer.findPage2Hits.Load())
	}
	mu.Lock()
	sawSecret := len(stdinSecrets) >= 3 && stdinSecrets[0] == mongoSecret
	mu.Unlock()
	if !sawSecret {
		t.Fatal("installed Mongo worker did not receive host-resolved secret on private stdin pipe")
	}

	// 3. Causal supports=false fallback: multi-statement read falls back to host peer
	//    without calling worker run.
	multiBody, _ := json.Marshal(map[string]any{
		"statement": findStmt + "; " + findStmt,
		"node":      "db:shop",
		"max_rows":  2,
		"read_only": true,
	})
	wMulti := call(t, handler, "POST", base+"query", string(multiBody), rootToken, nil)
	status(t, wMulti, 200)
	if workerRuns.Load() != 3 || peer.findPage1Hits.Load() != 2 {
		t.Fatalf("causal supports=false host fallback failed: workerRuns=%d peerP1=%d", workerRuns.Load(), peer.findPage1Hits.Load())
	}

	// 4. Live POST /db/cancel routes query_cancel with tracked operation_id to worker.
	holdNextRun.Store(true)
	cancelDone := make(chan int, 1)
	go func() {
		holdBody, _ := json.Marshal(map[string]any{
			"statement": findStmt,
			"query_id":  "mongo-worker-cancel-287",
			"node":      "db:shop",
			"max_rows":  2,
			"read_only": true,
		})
		res := call(t, handler, "POST", base+"query", string(holdBody), rootToken, nil)
		cancelDone <- res.Code
	}()
	select {
	case <-heldStarted:
	case <-time.After(4 * time.Second):
		t.Fatal("held Mongo worker read never started")
	}
	status(t, call(t, handler, "POST", base+"cancel", `{"query_id":"mongo-worker-cancel-287"}`, rootToken, nil), 200)
	select {
	case code := <-cancelDone:
		if code == 200 {
			t.Fatal("canceled Mongo worker read unexpectedly returned 200")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("canceled Mongo worker read did not exit")
	}
	if canceledOp.Load() == 0 {
		t.Fatal("expected non-zero operation_id sent to worker query_cancel")
	}

	// 5. Scoped viewer db_browse succeeds before revocation; live policy revocation immediately
	//    denies both /db/schema/children and /db/query (403 no_matching_allow) with 0 extra worker
	//    or peer calls.
	status(t, call(t, handler, "POST", base+"schema/children", `{"path":"db:shop"}`, viewerToken, nil), 200)
	pol2, err := repo.GetPolicy(ctx, access.Connection, savedMongo.ID)
	if err != nil {
		t.Fatal(err)
	}
	kept := make([]access.AccessRule, 0, len(pol2.Rules))
	for _, r := range pol2.Rules {
		if r.ID != "m287-shop" {
			kept = append(kept, r)
		}
	}
	pol2.Rules = kept
	if _, err := repo.PutPolicy(ctx, pol2, pol2.Revision, access.AccessActor{RealUserID: root.ID}); err != nil {
		t.Fatal(err)
	}
	callsBeforeRevoke := workerCalls.Load()
	collHitsBeforeRevoke := peer.listCollHits.Load()
	wRevBrowse := call(t, handler, "POST", base+"schema/children", `{"path":"db:shop"}`, viewerToken, nil)
	status(t, wRevBrowse, 403)
	wRevQuery := call(t, handler, "POST", base+"query", string(readBody), viewerToken, nil)
	status(t, wRevQuery, 403)
	if !strings.Contains(wRevQuery.Body.String(), "no_matching_allow") {
		t.Fatalf("expected revoked viewer no_matching_allow, got: %s", wRevQuery.Body.String())
	}
	if workerCalls.Load() != callsBeforeRevoke || peer.listCollHits.Load() != collHitsBeforeRevoke {
		t.Fatalf("revoked viewer reached worker or peer: worker=%d->%d collHits=%d->%d", callsBeforeRevoke, workerCalls.Load(), collHitsBeforeRevoke, peer.listCollHits.Load())
	}

	// 6. Remembered SQLite profile remains byte-identically unmutated.
	wAfter := call(t, handler, "GET", "/api/v1/workspaces/"+ws.ID+"/connections", "", rootToken, nil)
	status(t, wAfter, 200)
	if wAfter.Body.String() != beforeListJSON {
		t.Fatalf("saved MongoDB profile mutated after worker use:\nbefore=%s\nafter=%s", beforeListJSON, wAfter.Body.String())
	}
}
