// Package httphead provides the verified API Client worker's one-hop HTTP transport.
package httphead

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/itzikiusa/otto-plugin-api/internal/workertelemetry"
)

const (
	version         = 1
	maxRequestFrame = 512 * 1024
	maxInFlight     = 16
)

type request struct {
	Version      int             `json:"version"`
	ID           uint64          `json:"id"`
	Operation    string          `json:"operation"`
	URL          string          `json:"url"`
	Address      string          `json:"address"`
	TimeoutMS    int64           `json:"timeout_ms"`
	PoolScope    string          `json:"pool_scope"`
	RedirectHint bool            `json:"redirect_hint"`
	BodyMode     string          `json:"body_mode"`
	Body         []byte          `json:"body"`
	Headers      []requestHeader `json:"headers"`
	StreamID     uint64          `json:"stream_id"`
	MaxBytes     int             `json:"max_bytes"`
	Telemetry    json.RawMessage `json:"telemetry"`
}

type requestHeader struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type head struct {
	Status  int              `json:"status"`
	Headers []responseHeader `json:"headers"`
}

type responseHeader struct {
	Key   string `json:"key"`
	Value []byte `json:"value"`
}

type fault struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

type reply struct {
	Version   int                          `json:"version"`
	ID        uint64                       `json:"id"`
	Output    any                          `json:"output,omitempty"`
	Error     *fault                       `json:"error,omitempty"`
	Telemetry *workertelemetry.Measurement `json:"telemetry,omitempty"`
}

// Serve reads cancellation while a socket is waiting for its response. Only the
// host acknowledges an outbound operation, so a cancelled or retired worker
// never replays a request on another connection.
func Serve(in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4096), maxRequestFrame)
	var output sync.Mutex
	encoder := json.NewEncoder(out)
	write := func(r reply) error {
		output.Lock()
		defer output.Unlock()
		return encoder.Encode(r)
	}

	writePacket := func(packet []byte) error {
		output.Lock()
		defer output.Unlock()
		n, err := out.Write(packet)
		if err == nil && n != len(packet) {
			return io.ErrShortWrite
		}
		return err
	}
	var pool connectionPool
	defer pool.close()
	get := getStreams{active: make(map[uint64]*getStream), write: write, writePacket: writePacket, pool: &pool}
	defer get.shutdown()
	var running sync.Mutex
	operations := make(map[uint64]context.CancelFunc)
	var wg sync.WaitGroup
	defer func() {
		running.Lock()
		for _, cancel := range operations {
			cancel()
		}
		running.Unlock()
		wg.Wait()
	}()

	for scanner.Scan() {
		var frame request
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil || frame.Version != version || frame.ID == 0 {
			return errors.New("invalid HTTP HEAD worker frame")
		}
		switch frame.Operation {
		case "capability":
			if err := write(reply{Version: version, ID: frame.ID, Output: map[string]int{"protocol": version, "get_stream": 1, "get_binary": 1, "get_redirect_hint": 1, "post_body": 1}}); err != nil {
				return err
			}
		case "get", "post":
			if frame.TimeoutMS < 1 || frame.TimeoutMS > 120_000 {
				if err := get.respond(frame, nil, &fault{Code: "invalid", Detail: "invalid HTTP stream timeout"}, workertelemetry.Invocation{}); err != nil {
					return err
				}
				continue
			}
			if err := get.start(frame); err != nil {
				return err
			}
		case "get_next", "get_body":
			budget := maxGetChunk
			if frame.Operation == "get_body" {
				budget = maxGetBody
			}
			if frame.MaxBytes < 1 || frame.MaxBytes > budget {
				if err := get.respond(frame, nil, &fault{Code: "invalid", Detail: "invalid GET chunk budget"}, workertelemetry.Invocation{}); err != nil {
					return err
				}
				continue
			}
			if err := get.next(frame); err != nil {
				return err
			}
		case "get_close":
			get.cancel(frame.StreamID)
			if err := get.respond(frame, map[string]bool{"closed": true}, nil, workertelemetry.Invocation{}); err != nil {
				return err
			}
		case "cancel":
			get.cancel(frame.ID)
			running.Lock()
			if cancel := operations[frame.ID]; cancel != nil {
				cancel()
			}
			running.Unlock()
		case "head":
			running.Lock()
			if _, duplicate := operations[frame.ID]; duplicate || len(operations) >= maxInFlight {
				running.Unlock()
				if err := write(reply{Version: version, ID: frame.ID, Error: &fault{Code: "upstream", Detail: "HEAD transport busy"}}); err != nil {
					return err
				}
				continue
			}
			if frame.TimeoutMS < 1 || frame.TimeoutMS > 120_000 {
				running.Unlock()
				if err := write(reply{Version: version, ID: frame.ID, Error: &fault{Code: "invalid", Detail: "invalid HEAD timeout"}}); err != nil {
					return err
				}
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(frame.TimeoutMS)*time.Millisecond)
			operations[frame.ID] = cancel
			running.Unlock()
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer cancel()
				invocation := workertelemetry.Start(frame.Telemetry)
				head, problem := pool.send(ctx, frame)
				running.Lock()
				delete(operations, frame.ID)
				running.Unlock()
				result := reply{Version: version, ID: frame.ID, Error: problem, Telemetry: invocation.Finish(problem == nil)}
				if problem == nil {
					result.Output = head
				}
				_ = write(result)
			}()
		default:
			if err := write(reply{Version: version, ID: frame.ID, Error: &fault{Code: "invalid", Detail: "unsupported HEAD worker operation"}}); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}
