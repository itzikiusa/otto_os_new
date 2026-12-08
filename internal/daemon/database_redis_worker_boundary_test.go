package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/redisworker"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type mountedRedisWorkerPipe struct {
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	done    chan struct{}
}

func (p *mountedRedisWorkerPipe) Stdin() io.WriteCloser { return p.stdinW }
func (p *mountedRedisWorkerPipe) Stdout() io.ReadCloser { return p.stdoutR }
func (p *mountedRedisWorkerPipe) Kill() error           { return p.stdinW.Close() }
func (p *mountedRedisWorkerPipe) Wait() error           { <-p.done; return nil }

// TestIntegratedConnectorsInstalledRedisWorkerBoundaryAuthAndProfilePreservation proves:
//  1. Unauthorized callers (401 anonymous, 404/403 ungranted viewer, 403 out-of-scope db:1,
//     and KEYS * guard) fail closed BEFORE the installed Redis worker is ever spawned (spawns == 0).
//  2. Authorized Redis /db/test, /db/schema, and /db/query delegate over private NDJSON stdin/stdout
//     to the installed worker (spawns == 1), delivering resolved credentials only on stdin (never in HTTP JSON).
//  3. Live policy revocation immediately blocks follow-up viewer calls with 0 additional worker calls.
//  4. All saved SQLite profiles (Redis + Postgres) remain byte-identically unmutated across worker use.
func TestIntegratedConnectorsInstalledRedisWorkerBoundaryAuthAndProfilePreservation(t *testing.T) {
	t.Parallel()
	const redisSecret = "redis-worker-secret-284"

	var spawns atomic.Int32
	var workerCalls atomic.Int32
	var eofSeen atomic.Bool
	var mu sync.Mutex
	var stdinSecrets []string

	starter := func(_ string) (redisworker.Process, error) {
		spawns.Add(1)
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer outW.Close()
			scanner := bufio.NewScanner(inR)
			scanner.Buffer(make([]byte, 4096), 16*1024*1024)
			for scanner.Scan() {
				var req struct {
					Version   int    `json:"version"`
					ID        uint64 `json:"id"`
					Operation string `json:"operation"`
					Config    *struct {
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
				var out any
				switch req.Operation {
				case "test":
					out = model.TestResult{OK: true, Message: "PONG"}
				case "schema_root":
					out = map[string]any{
						"nodes": []model.SchemaNode{model.NewSchemaNode("db:0", "db0", model.NodeDatabase).Expandable()},
					}
				case "schema_children":
					out = []model.SchemaNode{model.NewSchemaNode("db:0/key:otto:284", "otto:284", model.NodeKey)}
				case "run":
					out = model.QueryResult{
						Columns: []model.Column{model.TypedColumn("value", "string")},
						Rows:    [][]any{{"installed-redis-worker-284-ok"}},
					}
				case "evict_idle":
					out = 0
				}
				reply, _ := json.Marshal(map[string]any{
					"version": 1,
					"id":      req.ID,
					"output":  out,
				})
				_, _ = outW.Write(append(reply, '\n'))
			}
			eofSeen.Store(true)
		}()
		return &mountedRedisWorkerPipe{stdinW: inW, stdoutR: outR, done: done}, nil
	}

	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.RedisWorkerPath = "/abs/installed/otto-plugin-connectors"
		o.redisWorkerStart = starter
	})
	handler := f.app.handler
	ctx := context.Background()

	root, rootToken := seedAccount(t, f, "c284-root", true)
	viewer, viewerToken := seedAccount(t, f, "c284-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Installed Redis Worker 284", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}

	// Save Redis + Postgres profiles; capture baseline listing before any worker use.
	createRedis := fmt.Sprintf(`{"name":"Saved Redis 284","kind":"redis","params":{"host":"127.0.0.1","port":6379,"db":0},"secret":%q,"environment":"dev","read_only":true}`, redisSecret)
	wR := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createRedis, rootToken, nil)
	status(t, wR, 200)
	if strings.Contains(wR.Body.String(), redisSecret) {
		t.Fatal("create connection response leaked Redis secret")
	}
	var savedRedis connectionsrepo.Connection
	if err := json.Unmarshal(wR.Body.Bytes(), &savedRedis); err != nil {
		t.Fatal(err)
	}

	createPG := `{"name":"Saved PG 284","kind":"postgres","params":{"host":"127.0.0.1","port":5432,"database":"app","user":"ro"},"environment":"prod","read_only":true}`
	wPG := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", createPG, rootToken, nil)
	status(t, wPG, 200)

	wBefore := call(t, handler, "GET", "/api/v1/workspaces/"+ws.ID+"/connections", "", rootToken, nil)
	status(t, wBefore, 200)
	beforeListJSON := wBefore.Body.String()

	base := "/api/v1/connections/" + savedRedis.ID + "/db/"

	// 1. Denied callers & KEYS * guard MUST fail closed BEFORE spawning installed worker (spawns == 0).
	status(t, call(t, handler, "GET", base+"schema", "", "", nil), 401)
	status(t, call(t, handler, "GET", base+"schema", "", viewerToken, nil), 404)
	wKeys := call(t, handler, "POST", base+"query", `{"statement":"KEYS *","read_only":true}`, rootToken, nil)
	if wKeys.Code != 403 && wKeys.Code != 409 {
		t.Fatalf("expected 403/409 for blocked KEYS *, got %d: %s", wKeys.Code, wKeys.Body.String())
	}

	// Grant viewer db_browse ONLY on db:0 (NOT db:1).
	repo := access.NewResourceAccessRepo(f.store)
	pol, err := repo.GetPolicy(ctx, access.Connection, savedRedis.ID)
	if err != nil {
		t.Fatal(err)
	}
	dbZeroOnly := []string{"0"}
	pol.Rules = append(pol.Rules,
		access.AccessRule{ID: "r284-disc", SubjectKind: access.SubjectUser, SubjectID: viewer.ID, Effect: access.Allow, Operations: []string{"discover"}},
		access.AccessRule{ID: "r284-db0", SubjectKind: access.SubjectUser, SubjectID: viewer.ID, Effect: access.Allow, Operations: []string{"db_browse"}, Children: &dbZeroOnly},
	)
	if _, err := repo.PutPolicy(ctx, pol, pol.Revision, access.AccessActor{RealUserID: root.ID}); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, handler, "POST", base+"schema/children", `{"path":"db:1"}`, viewerToken, nil), 403)
	if spawns.Load() != 0 {
		t.Fatalf("unauthorized / guarded callers spawned installed Redis worker: spawns=%d", spawns.Load())
	}

	// 2. Authorized owner & scoped viewer execute through single lazily-spawned worker.
	wTest := call(t, handler, "POST", base+"test", `{}`, rootToken, nil)
	status(t, wTest, 200)
	if !strings.Contains(wTest.Body.String(), `"ok":true`) {
		t.Fatalf("unexpected /db/test response: %s", wTest.Body.String())
	}
	status(t, call(t, handler, "GET", base+"schema", "", rootToken, nil), 200)
	status(t, call(t, handler, "POST", base+"schema/children", `{"path":"db:0"}`, viewerToken, nil), 200)
	wQuery := call(t, handler, "POST", base+"query", `{"statement":"GET otto:284","node":"db:0","read_only":true}`, rootToken, nil)
	status(t, wQuery, 200)
	if !strings.Contains(wQuery.Body.String(), "installed-redis-worker-284-ok") {
		t.Fatalf("unexpected worker query response: %s", wQuery.Body.String())
	}
	if strings.Contains(wQuery.Body.String(), redisSecret) {
		t.Fatal("query response leaked Redis secret")
	}
	if spawns.Load() != 1 {
		t.Fatalf("expected exactly 1 installed worker spawn, got %d", spawns.Load())
	}
	mu.Lock()
	sawSecretOnStdin := len(stdinSecrets) > 0 && stdinSecrets[0] == redisSecret
	mu.Unlock()
	if !sawSecretOnStdin {
		t.Fatal("installed worker did not receive resolved Redis secret on private stdin pipe")
	}

	// 3. Live policy revocation denies viewer immediately with 0 additional worker calls.
	pol2, err := repo.GetPolicy(ctx, access.Connection, savedRedis.ID)
	if err != nil {
		t.Fatal(err)
	}
	kept := make([]access.AccessRule, 0, len(pol2.Rules))
	for _, r := range pol2.Rules {
		if r.ID != "r284-db0" {
			kept = append(kept, r)
		}
	}
	pol2.Rules = kept
	if _, err := repo.PutPolicy(ctx, pol2, pol2.Revision, access.AccessActor{RealUserID: root.ID}); err != nil {
		t.Fatal(err)
	}
	callsBeforeRevoke := workerCalls.Load()
	status(t, call(t, handler, "POST", base+"schema/children", `{"path":"db:0"}`, viewerToken, nil), 403)
	if workerCalls.Load() != callsBeforeRevoke {
		t.Fatalf("revoked viewer reached installed Redis worker: before=%d after=%d", callsBeforeRevoke, workerCalls.Load())
	}

	// 4. Saved SQLite profiles remain byte-identically unmutated.
	wAfter := call(t, handler, "GET", "/api/v1/workspaces/"+ws.ID+"/connections", "", rootToken, nil)
	status(t, wAfter, 200)
	if wAfter.Body.String() != beforeListJSON {
		t.Fatalf("saved profiles mutated after worker use:\nbefore=%s\nafter=%s", beforeListJSON, wAfter.Body.String())
	}
}
