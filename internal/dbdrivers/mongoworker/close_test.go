package mongoworker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

type closeBase struct {
	stubMongoDriver
	closed string
}

func (d *closeBase) Close(_ context.Context, key string) { d.closed = key }

func TestCloseCancelsOnlyScopedReadOnOriginalWorker(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan struct{})
	runs := make(chan wireRequest, 2)
	cancels := make(chan wireRequest, 2)
	worker := &pipeProcess{stdinW: inW, stdoutR: outR, done: done}
	respond := func(id uint64, output string) error {
		return json.NewEncoder(outW).Encode(wireResponse{Version: protocolVersion, ID: id, Output: json.RawMessage(output)})
	}
	go func() {
		defer close(done)
		defer outW.Close()
		scanner := bufio.NewScanner(inR)
		for scanner.Scan() {
			var req wireRequest
			if json.Unmarshal(scanner.Bytes(), &req) != nil {
				return
			}
			switch req.Operation {
			case "supports":
				if respond(req.ID, "true") != nil {
					return
				}
			case "run":
				runs <- req
			case "cancel":
				cancels <- req
			default:
				return
			}
		}
	}()

	base := &closeBase{}
	var starts atomic.Int32
	driver, err := New(base, Options{
		Executable: "/fixture/otto-plugin-connectors",
		Start: func(string) (Process, error) {
			if starts.Add(1) != 1 {
				return nil, errors.New("close opened a replacement worker")
			}
			return worker, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := driver.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Same target and credentials, different governed caller scopes.
	config := func(scope string) model.Config {
		return model.FromConfig(dbconfig.ResolvedConfig{
			Engine: dbconfig.Mongodb, Host: "127.0.0.1", Port: 27017,
			Params: map[string]json.RawMessage{"__access_scope": json.RawMessage(scope)},
		})
	}
	owner, sibling := config(`"owner"`), config(`"sibling"`)
	read := model.QueryRequest{Statement: "db.records.find({})", ReadOnly: true}
	startRead := func(caller context.Context, cfg model.Config) (wireRequest, <-chan error) {
		result := make(chan error, 1)
		go func() {
			_, err := driver.Run(caller, cfg, read)
			result <- err
		}()
		select {
		case req := <-runs:
			return req, result
		case <-ctx.Done():
			t.Fatal("fixture read did not reach the worker")
			return wireRequest{}, nil
		}
	}

	first, firstResult := startRead(ctx, owner)
	second, secondResult := startRead(ctx, sibling)
	driver.Close(ctx, owner.CacheKey())
	if base.closed != owner.CacheKey() {
		t.Fatal("host metadata pool did not retain its original scoped close")
	}
	select {
	case req := <-cancels:
		if req.ID != first.ID || req.ID == second.ID {
			t.Fatalf("close cancelled a different request: got %d want %d", req.ID, first.ID)
		}
	case <-ctx.Done():
		t.Fatal("scoped close did not signal the running installed request")
	}
	status, issue := core.AsProblem(<-firstResult)
	if status != 409 || issue.Code != "conflict" || issue.Message != "conflict: query was stopped before it returned a result" {
		t.Fatalf("saved close terminal status = %d, problem = %+v", status, issue)
	}
	select {
	case err := <-secondResult:
		t.Fatalf("sibling read ended during unrelated close: %v", err)
	default:
	}
	if err := respond(second.ID, `{"rows":[[7]]}`); err != nil {
		t.Fatal(err)
	}
	if err := <-secondResult; err != nil {
		t.Fatal(err)
	}
	disconnected, disconnect := context.WithCancel(ctx)
	defer disconnect()
	third, thirdResult := startRead(disconnected, sibling)
	disconnect()
	if err := <-thirdResult; !errors.Is(err, context.Canceled) {
		t.Fatalf("ordinary client cancellation was reclassified: %v", err)
	}
	if req := <-cancels; req.ID != third.ID {
		t.Fatalf("client cancellation signaled request %d, want %d", req.ID, third.ID)
	}
	expired, cancelExpired := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancelExpired()
	if _, err := driver.Run(expired, sibling, read); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ordinary caller deadline was reclassified: %v", err)
	}
	if starts.Load() != 1 {
		t.Fatalf("scoped close started %d worker processes", starts.Load())
	}
}
