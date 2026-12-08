package redisworker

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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

type pipeProcess struct {
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	done    chan struct{}
	killed  atomic.Bool
}

func (p *pipeProcess) Stdin() io.WriteCloser { return p.stdinW }
func (p *pipeProcess) Stdout() io.ReadCloser { return p.stdoutR }
func (p *pipeProcess) Kill() error           { p.killed.Store(true); return p.stdinW.Close() }
func (p *pipeProcess) Wait() error           { <-p.done; return nil }

func startFakeRedisWorker(fn func(wireRequest) wireResponse) (Process, *atomic.Bool) {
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

func TestRedisWorkerLazySpawnProtocolAndCleanShutdown(t *testing.T) {
	var spawns atomic.Int32
	var eofSeen *atomic.Bool
	var seenPass string

	drv, err := New(Options{
		Executable: "/abs/otto-plugin-connectors",
		Start: func(_ string) (Process, error) {
			spawns.Add(1)
			p, eof := startFakeRedisWorker(func(req wireRequest) wireResponse {
				if req.Config != nil && req.Config.Password != nil {
					seenPass = *req.Config.Password
				}
				switch req.Operation {
				case "test":
					b, _ := json.Marshal(model.TestResult{OK: true, Message: "PONG"})
					return wireResponse{Output: b}
				case "schema_root":
					b, _ := json.Marshal(map[string]any{
						"nodes": []model.SchemaNode{model.NewSchemaNode("db:0", "db0", model.NodeDatabase)},
					})
					return wireResponse{Output: b}
				case "run":
					b, _ := json.Marshal(model.QueryResult{
						Columns: []model.Column{model.TypedColumn("value", "string")},
						Rows:    [][]any{{"worker-redis-ok"}},
					})
					return wireResponse{Output: b}
				case "evict_idle":
					return wireResponse{Output: json.RawMessage("2")}
				default:
					return wireResponse{Error: &wireError{Code: "forbidden", Detail: "blocked"}}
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
		t.Fatalf("expected lazy spawn (0 spawns at New), got %d", spawns.Load())
	}

	pw := "stdin-only-secret-284"
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: dbconfig.Redis, Host: "127.0.0.1", Port: 6379, Password: &pw})

	res, err := drv.Test(context.Background(), cfg)
	if err != nil || !res.OK {
		t.Fatalf("Test failed: res=%+v err=%v", res, err)
	}
	if spawns.Load() != 1 || seenPass != pw {
		t.Fatalf("unexpected spawns=%d seenPass=%q", spawns.Load(), seenPass)
	}

	nodes, err := drv.SchemaRoot(context.Background(), cfg)
	if err != nil || len(nodes) != 1 || nodes[0].ID != "db:0" {
		t.Fatalf("SchemaRoot failed: nodes=%+v err=%v", nodes, err)
	}

	qres, err := drv.Run(context.Background(), cfg, model.QueryRequest{Statement: "GET otto:284"})
	if err != nil || len(qres.Rows) != 1 || qres.Rows[0][0] != "worker-redis-ok" {
		t.Fatalf("Run failed: qres=%+v err=%v", qres, err)
	}

	if evicted := drv.EvictIdle(context.Background(), time.Minute); evicted != 2 {
		t.Fatalf("EvictIdle=%d want 2", evicted)
	}

	if err := drv.Shutdown(); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if eofSeen == nil || !eofSeen.Load() {
		t.Fatal("worker did not observe clean stdin EOF on Shutdown")
	}
}

func TestRedisWorkerRejectsRelativePathAndSHA256MismatchBeforeSpawn(t *testing.T) {
	if _, err := New(Options{Executable: "relative/otto-plugin-connectors"}); err == nil {
		t.Fatal("expected relative executable path to fail closed")
	}

	bin := filepath.Join(t.TempDir(), "otto-plugin-connectors")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("different-bytes"))
	var spawns atomic.Int32
	drv, err := New(Options{
		Executable:     bin,
		ExpectedSHA256: hex.EncodeToString(sum[:]),
		Start: func(_ string) (Process, error) {
			spawns.Add(1)
			return nil, errors.New("must not spawn on digest mismatch")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: dbconfig.Redis, Host: "127.0.0.1", Port: 6379})
	_, err = drv.Test(context.Background(), cfg)
	var ce core.Error
	if !errors.As(err, &ce) || ce.Kind != core.Invalid {
		t.Fatalf("expected core.Invalid on SHA-256 mismatch, got %v", err)
	}
	if spawns.Load() != 0 {
		t.Fatalf("expected 0 spawns on SHA-256 mismatch, got %d", spawns.Load())
	}
}
