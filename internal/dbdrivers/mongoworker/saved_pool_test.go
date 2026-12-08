package mongoworker

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

type poolBase struct{ closeBase }

func (d *poolBase) Detach(string) model.Driver { return d }

func TestSavedPoolClosePinsOwnerGenerationAndWorker(t *testing.T) {
	frames := make(chan wireRequest, 20)
	var workers atomic.Int32
	var processes []*pipeProcess
	d, err := New(&poolBase{}, Options{
		Executable: "/fixture/otto-plugin-connectors",
		Start: func(string) (Process, error) {
			workers.Add(1)
			proc, _ := startFakeMongoWorker(func(req wireRequest) wireResponse {
				switch req.Operation {
				case "supports":
					return wireResponse{Output: json.RawMessage("true"), PoolClose: true}
				case "run", "pool_close", "query_cancel":
					frames <- req
					return wireResponse{Output: json.RawMessage("{}")}
				default:
					t.Errorf("unexpected operation %q", req.Operation)
					return wireResponse{Error: &wireError{Code: "invalid"}}
				}
			})
			processes = append(processes, proc.(*pipeProcess))
			return proc, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Shutdown() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	next := func(operation string) wireRequest {
		t.Helper()
		select {
		case req := <-frames:
			if req.Operation != operation {
				t.Fatalf("operation %q, want %q", req.Operation, operation)
			}
			return req
		case <-ctx.Done():
			t.Fatalf("missing %q frame", operation)
			return wireRequest{}
		}
	}
	config := func(owner string, password string) model.Config {
		cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: dbconfig.Mongodb, Host: "127.0.0.1", Port: 27017, Password: &password})
		return d.BindSavedPoolOwner(cfg, owner)
	}
	run := func(cfg model.Config) (uint64, *model.QueryHandle) {
		t.Helper()
		token := &model.CancelToken{}
		if _, err := d.RunTracked(ctx, cfg, model.QueryRequest{Statement: "db.records.find({})", ReadOnly: true}, token); err != nil {
			t.Fatal(err)
		}
		req := next("run")
		if _, leaked := req.Config.Params[savedPoolOwnerKey]; leaked || req.PoolID == 0 {
			t.Fatal("wire did not select an opaque pool generation")
		}
		return req.PoolID, token.Handle()
	}

	a, b := config("saved-a/caller-a", "first"), config("saved-b/caller-a", "first")
	oldA, _ := run(a)
	oldB, oldHandle := run(b)
	if oldA == oldB {
		t.Fatal("matching endpoint and credentials shared a generation across saved profiles")
	}
	if again, _ := run(a); again != oldA {
		t.Fatal("an unchanged authorized saved profile lost its pool")
	}
	captured := d.Detach(a.CacheKey())
	reopenedA, _ := run(a)
	if reopenedA <= oldB {
		t.Fatal("reopen did not allocate a later generation")
	}
	captured.Close(ctx, a.CacheKey())
	if got := next("pool_close").PoolID; got != oldA {
		t.Fatalf("late close addressed generation %d, want %d", got, oldA)
	}
	captured.Close(ctx, a.CacheKey())
	if got := next("pool_close").PoolID; got != oldA {
		t.Fatalf("duplicate close addressed generation %d, want %d", got, oldA)
	}
	if stillB, _ := run(b); stillB != oldB {
		t.Fatal("closing A retired B's admitted pool")
	}

	rotatedB := config("saved-b/caller-a", "later")
	freshB, _ := run(rotatedB)
	if freshB <= reopenedA {
		t.Fatal("same-length credential rotation reused a stale pool")
	}
	d.Close(ctx, b.CacheKey())
	if got := next("pool_close").PoolID; got != oldB {
		t.Fatalf("old credential close addressed generation %d, want %d", got, oldB)
	}
	if freshAgain, _ := run(rotatedB); freshAgain != freshB {
		t.Fatal("old credential close retired its replacement")
	}

	// An exited worker owns its old native resources. Neither a saved close nor
	// stale explicit cancel may issue an operation to the replacement session.
	staleClose := d.Detach(rotatedB.CacheKey())
	ended := d.session
	if err := processes[0].stdinW.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended.done:
	case <-ctx.Done():
		t.Fatal("fixture worker did not report EOF")
	}
	if id, _ := run(a); id != 1 || workers.Load() != 2 {
		t.Fatal("replacement did not get its own generation namespace")
	}
	staleClose.Close(ctx, rotatedB.CacheKey())
	if err := d.Cancel(ctx, b, *oldHandle); err == nil {
		t.Fatal("stale query cancel reported ownership of replacement")
	}
	select {
	case req := <-frames:
		t.Fatalf("stale operation reached replacement: %s", req.Operation)
	default:
	}
}

func TestClosedPreparedReadCannotAllocateGenerationAtWriteGate(t *testing.T) {
	sess := &workerSession{}
	pool := &savedReadPool{session: sess}
	// This intent was registered in the host before reaching the writer.
	// An authorized close retiring it before dispatch must leave no wire frame.
	pool.retired.Store(true)
	err := sess.sendFrame(wireRequest{Operation: "run", pool: pool})
	if err == nil || errors.Is(err, context.Canceled) || pool.id.Load() != 0 || sess.nextPool != 0 {
		t.Fatalf("revoked read crossed the writer gate: err=%v id=%d sequence=%d", err, pool.id.Load(), sess.nextPool)
	}
}

func TestLegacyMongoSavedCloseDoesNotSendPoolFrames(t *testing.T) {
	frames := make(chan wireRequest, 3)
	var starts int
	d, err := New(&poolBase{}, Options{
		Executable: "/fixture/otto-plugin-connectors",
		Start: func(string) (Process, error) {
			starts++
			proc, _ := startFakeMongoWorker(func(req wireRequest) wireResponse {
				frames <- req
				if req.Operation == "supports" {
					return wireResponse{Output: json.RawMessage("true")}
				}
				return wireResponse{Output: json.RawMessage("{}")}
			})
			return proc, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Shutdown() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cfg := d.BindSavedPoolOwner(model.FromConfig(dbconfig.ResolvedConfig{
		Engine: dbconfig.Mongodb, Host: "127.0.0.1", Port: 27017,
	}), "saved/legacy")
	if _, err := d.Run(ctx, cfg, model.QueryRequest{Statement: "db.records.find({})", ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	if got := <-frames; got.Operation != "supports" || got.Config != nil {
		t.Fatal("legacy supports frame changed")
	}
	if got := <-frames; got.Operation != "run" || got.PoolID != 0 || len(got.Config.Params) != 0 {
		t.Fatalf("legacy run frame changed: %q", got.Operation)
	}
	d.Close(ctx, cfg.CacheKey())
	select {
	case req := <-frames:
		t.Fatalf("unnegotiated pool operation %q", req.Operation)
	default:
	}
	if starts != 1 {
		t.Fatalf("legacy close started %d workers", starts)
	}
}
