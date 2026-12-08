package mongoworker

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"otto/internal/core"
	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

type stubMongoDriver struct {
	model.Driver
	hostRuns atomic.Int32
}

func (s *stubMongoDriver) Engine() model.Engine { return model.Mongodb }
func (s *stubMongoDriver) RunTracked(_ context.Context, _ model.Config, _ model.QueryRequest, _ *model.CancelToken) (model.QueryResult, error) {
	s.hostRuns.Add(1)
	return model.QueryResult{Columns: []model.Column{{Name: "host"}}, Rows: [][]any{{"host-path"}}}, nil
}

type pipeProcess struct {
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	done    chan struct{}
}

func (p *pipeProcess) Stdin() io.WriteCloser { return p.stdinW }
func (p *pipeProcess) Stdout() io.ReadCloser { return p.stdoutR }
func (p *pipeProcess) Kill() error           { return p.stdinW.Close() }
func (p *pipeProcess) Wait() error           { <-p.done; return nil }

func startFakeMongoWorker(fn func(wireRequest) wireResponse) (Process, *atomic.Bool) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan struct{})
	eofSeen := &atomic.Bool{}
	go func() {
		defer close(done)
		defer outW.Close()
		var wmu sync.Mutex
		scanner := bufio.NewScanner(inR)
		scanner.Buffer(make([]byte, 4096), maxFrameBytes)
		for scanner.Scan() {
			var req wireRequest
			if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
				return
			}
			if req.Operation == "cancel" {
				continue
			}
			resp := fn(req)
			resp.Version = protocolVersion
			resp.ID = req.ID
			raw, _ := json.Marshal(resp)
			wmu.Lock()
			_, _ = outW.Write(append(raw, '\n'))
			wmu.Unlock()
		}
		eofSeen.Store(true)
	}()
	return &pipeProcess{stdinW: inW, stdoutR: outR, done: done}, eofSeen
}

func TestMongoReadWorkerLazySpawnParityCancelAndFallbacks(t *testing.T) {
	var spawns atomic.Int32
	var workerRuns atomic.Int32
	var eofSeen *atomic.Bool
	var seenPass string
	var canceledOpID atomic.Uint64

	base := &stubMongoDriver{}
	drv, err := New(base, Options{
		Executable: "/abs/otto-plugin-connectors",
		Start: func(_ string) (Process, error) {
			spawns.Add(1)
			p, eof := startFakeMongoWorker(func(req wireRequest) wireResponse {
				if req.Config != nil && req.Config.Password != nil {
					seenPass = *req.Config.Password
				}
				switch req.Operation {
				case "supports":
					supported := req.Query != nil && !strings.Contains(req.Query.Statement, ";") && !strings.Contains(req.Query.Statement, ".skip(")
					if supported {
						return wireResponse{Output: json.RawMessage("true")}
					}
					return wireResponse{Output: json.RawMessage("false")}
				case "run":
					workerRuns.Add(1)
					lim := uint64(2)
					var cur any = "cursor-p2"
					b, _ := json.Marshal(model.QueryResult{
						Columns:     []model.Column{{Name: "_id"}, {Name: "status"}},
						Rows:        [][]any{{1, "open"}, {2, "open"}},
						Truncated:   true,
						AutoLimited: &lim,
						NextCursor:  &cur,
					})
					return wireResponse{Output: b}
				case "query_cancel":
					canceledOpID.Store(req.OperationID)
					return wireResponse{Output: json.RawMessage("true")}
				default:
					return wireResponse{Error: &wireError{Code: "invalid", Detail: "unexpected op"}}
				}
			})
			eofSeen = eof
			return p, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if spawns.Load() != 0 {
		t.Fatalf("expected lazy spawn (0 at New), got %d", spawns.Load())
	}

	pw := "mongo-stdin-only-secret-287"
	cfg := model.FromConfig(dbconfig.ResolvedConfig{
		Engine:   dbconfig.Mongodb,
		Host:     "127.0.0.1",
		Port:     27017,
		Password: &pw,
		Params: map[string]json.RawMessage{
			"conn_string": json.RawMessage(`"mongodb://app:{secret}@127.0.0.1:27017/shop"`),
		},
	})

	// 1. Non-read-only query stays on host base without spawning worker.
	hostRes, err := drv.Run(context.Background(), cfg, model.QueryRequest{Statement: `{"collection":"orders","op":"insertOne"}`, ReadOnly: false})
	if err != nil || base.hostRuns.Load() != 1 || spawns.Load() != 0 || len(hostRes.Rows) != 1 {
		t.Fatalf("expected non-read-only query to stay on host base: runs=%d spawns=%d err=%v", base.hostRuns.Load(), spawns.Load(), err)
	}

	// 2. Saved read-only query routes through single lazily-spawned worker with exact parity.
	tok := &model.CancelToken{}
	qres, err := drv.RunTracked(context.Background(), cfg, model.QueryRequest{
		Statement: `{"collection":"orders","op":"find","filter":{"status":"open"}}`,
		ReadOnly:  true,
	}, tok)
	if err != nil || len(qres.Rows) != 2 || !qres.Truncated || qres.AutoLimited == nil || *qres.AutoLimited != 2 || qres.NextCursor == nil {
		t.Fatalf("RunTracked parity mismatch: %+v err=%v", qres, err)
	}
	if spawns.Load() != 1 || workerRuns.Load() != 1 || seenPass != pw {
		t.Fatalf("unexpected spawns=%d runs=%d seenPass=%q", spawns.Load(), workerRuns.Load(), seenPass)
	}

	// 3. __read_only_execution param (used by /db/mcp-query & scoped db_query) also delegates to worker.
	mcpCfg := model.FromConfig(dbconfig.ResolvedConfig{
		Engine:   dbconfig.Mongodb,
		Host:     "127.0.0.1",
		Port:     27017,
		Password: &pw,
		Params: map[string]json.RawMessage{
			"__read_only_execution": json.RawMessage(`true`),
		},
	})
	if _, err := drv.Run(context.Background(), mcpCfg, model.QueryRequest{
		Statement: `{"collection":"orders","op":"find","filter":{"status":"open"}}`,
		ReadOnly:  false,
	}); err != nil || workerRuns.Load() != 2 {
		t.Fatalf("expected __read_only_execution read to delegate to worker: runs=%d err=%v", workerRuns.Load(), err)
	}

	// 4. Causal fallback: supports=false falls back to host without calling worker run.
	if _, err := drv.Run(context.Background(), cfg, model.QueryRequest{
		Statement: `db.orders.find({}).skip(1)`,
		ReadOnly:  true,
	}); err != nil || base.hostRuns.Load() != 2 || workerRuns.Load() != 2 {
		t.Fatalf("expected supports=false fallback to host: hostRuns=%d workerRuns=%d err=%v", base.hostRuns.Load(), workerRuns.Load(), err)
	}

	// 5. Tracked handle drives query_cancel on the worker; Shutdown closes cleanly.
	h := tok.Handle()
	if h == nil || h.ID == 0 {
		t.Fatal("expected worker cancel handle to be recorded on CancelToken")
	}
	if err := drv.Cancel(context.Background(), cfg, *h); err != nil || canceledOpID.Load() != h.ID {
		t.Fatalf("Cancel failed: err=%v canceled=%d want=%d", err, canceledOpID.Load(), h.ID)
	}
	if err := drv.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if eofSeen == nil || !eofSeen.Load() {
		t.Fatal("worker did not observe clean stdin EOF on Shutdown")
	}
}

func TestMongoReadWorkerRequiresAbsolutePathAndMandatoryAttestedSHA256(t *testing.T) {
	base := &stubMongoDriver{}
	if _, err := New(base, Options{Executable: "relative/otto-plugin-connectors", ExpectedSHA256: hex.EncodeToString(make([]byte, 32))}); err == nil {
		t.Fatal("expected relative path to fail closed")
	}
	if _, err := New(base, Options{Executable: "/abs/otto-plugin-connectors"}); err == nil {
		t.Fatal("expected missing mandatory attested SHA-256 to fail closed")
	}

	bin := filepath.Join(t.TempDir(), "otto-plugin-connectors")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("mismatch"))
	var spawns atomic.Int32
	drv, err := New(base, Options{
		Executable:     bin,
		ExpectedSHA256: hex.EncodeToString(sum[:]),
		Start: func(_ string) (Process, error) {
			spawns.Add(1)
			return nil, errors.New("must not spawn")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: dbconfig.Mongodb, Host: "127.0.0.1", Port: 27017})
	_, err = drv.Run(context.Background(), cfg, model.QueryRequest{
		Statement: `{"collection":"orders","op":"find"}`,
		ReadOnly:  true,
	})
	var ce core.Error
	if !errors.As(err, &ce) || ce.Kind != core.Invalid {
		t.Fatalf("expected core.Invalid on SHA-256 mismatch, got %v", err)
	}
	if spawns.Load() != 0 {
		t.Fatalf("expected 0 spawns on digest mismatch, got %d", spawns.Load())
	}
}
