package httphead

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/itzikiusa/otto-plugin-api/internal/workertelemetry"
)

const maxGetChunk = 64 * 1024

var errHTTP10TransferEncoding = errors.New("unexpected transfer-encoding parsed")

type getHead struct {
	head
	StreamID      uint64 `json:"stream_id"`
	ContentLength *int64 `json:"content_length"`
	RedirectPath  string `json:"redirect_path,omitempty"`
}

type getChunk struct {
	Chunk []byte `json:"chunk,omitempty"`
	Done  bool   `json:"done"`
}

type getStream struct {
	cancel context.CancelFunc
	pull   chan request
	// These fields are only accessed under getStreams.mu.
	ready   bool
	pending uint64
	mode    string
}

type getStreams struct {
	mu          sync.Mutex
	active      map[uint64]*getStream
	wg          sync.WaitGroup
	write       func(reply) error
	writePacket func([]byte) error
	pool        *connectionPool
}

func (g *getStreams) start(frame request) error {
	g.mu.Lock()
	if len(g.active) >= maxInFlight || g.active[frame.ID] != nil {
		g.mu.Unlock()
		return g.respond(frame, nil, &fault{Code: "upstream", Detail: frame.Operation + "_busy"}, workertelemetry.Invocation{})
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(frame.TimeoutMS)*time.Millisecond)
	stream := &getStream{cancel: cancel, pull: make(chan request, 1)}
	g.active[frame.ID] = stream
	g.mu.Unlock()
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		defer cancel()
		defer func() {
			g.mu.Lock()
			if g.active[frame.ID] == stream {
				delete(g.active, frame.ID)
			}
			g.mu.Unlock()
		}()
		g.send(ctx, frame, stream)
	}()
	return nil
}

func (g *getStreams) next(frame request) error {
	g.mu.Lock()
	stream := g.active[frame.StreamID]
	if stream == nil || !stream.ready || stream.pending != 0 {
		g.mu.Unlock()
		return g.respond(frame, nil, &fault{Code: "upstream", Detail: "get_inactive"}, workertelemetry.Invocation{})
	}
	if stream.mode != "" && stream.mode != frame.Operation {
		g.mu.Unlock()
		return g.respond(frame, nil, &fault{Code: "invalid", Detail: "GET body mode already selected"}, workertelemetry.Invocation{})
	}
	stream.mode = frame.Operation
	stream.pending = frame.ID
	stream.pull <- frame
	g.mu.Unlock()
	return nil
}

func (g *getStreams) cancel(id uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if stream := g.active[id]; stream != nil {
		stream.cancel()
		return
	}
	for _, stream := range g.active {
		if stream.pending == id {
			stream.cancel()
			return
		}
	}
}

func (g *getStreams) shutdown() {
	g.mu.Lock()
	for _, stream := range g.active {
		stream.cancel()
	}
	g.mu.Unlock()
	g.wg.Wait()
}

func (g *getStreams) respond(frame request, output any, problem *fault, invocation workertelemetry.Invocation) error {
	return g.write(reply{
		Version: version, ID: frame.ID, Output: output, Error: problem,
		Telemetry: invocation.Finish(problem == nil),
	})
}

func (g *getStreams) send(ctx context.Context, frame request, stream *getStream) {
	invocation := workertelemetry.Start(frame.Telemetry)
	method := http.MethodGet
	if frame.Operation == "post" {
		method = http.MethodPost
	}
	req, addr, problem := pinnedRequest(ctx, frame, method)
	if problem != nil {
		_ = g.respond(frame, nil, problem, invocation)
		return
	}
	key, reusable := newPoolKey(addr, frame.PoolScope)
	var conn net.Conn
	if reusable {
		conn = g.pool.take(key)
	}
	if conn == nil {
		var err error
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", addr.String())
		if err != nil {
			_ = g.respond(frame, nil, streamFailure(frame.Operation, ctx, err, "connect"), invocation)
			return
		}
	}
	retained := false
	defer func() {
		if !retained {
			_ = conn.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if problem := writePinned(ctx, req, conn); problem != nil {
		_ = g.respond(frame, nil, streamFault(frame.Operation, problem), invocation)
		return
	}
	outer := bufio.NewReader(conn)
	parsed, rows, bodyReader, err := readGetHead(outer, req)
	if err != nil {
		_ = g.respond(frame, nil, streamFailure(frame.Operation, ctx, err, "headers"), invocation)
		return
	}
	if parsed.StatusCode == http.StatusSwitchingProtocols {
		// Ordinary sends report the 101 head with an empty HTTP body. No
		// caller can take ownership of the upgraded socket on this path.
		_ = conn.Close()
	}
	output := getHead{head: head{Status: parsed.StatusCode, Headers: rows}, StreamID: frame.ID}
	if parsed.ContentLength >= 0 {
		output.ContentLength = &parsed.ContentLength
	}
	if frame.RedirectHint {
		output.RedirectPath = redirectPath(parsed.StatusCode, parsed.Header.Values("Location"))
	}
	g.mu.Lock()
	stream.ready = true
	g.mu.Unlock()
	if g.respond(frame, output, nil, invocation) != nil {
		return
	}
	// Closing the socket aborts an unconsumed stream. Response.Body.Close
	// can drain the source and must not run on early termination.
	var tail error
	for {
		select {
		case <-ctx.Done():
			g.mu.Lock()
			delete(g.active, frame.ID)
			g.mu.Unlock()
			select {
			case waiting := <-stream.pull:
				_ = g.respond(waiting, nil, streamFailure(frame.Operation, ctx, ctx.Err(), "body"), workertelemetry.Start(waiting.Telemetry))
			default:
			}
			return
		case pull := <-stream.pull:
			sample := workertelemetry.Start(pull.Telemetry)
			if pull.Operation == "get_body" {
				report, issue, err := g.pushBody(ctx, pull, parsed.Body, frame.Operation)
				g.mu.Lock()
				delete(g.active, frame.ID)
				g.mu.Unlock()
				if err != nil {
					return
				}
				if reusable && issue == nil && !report.Capped && !parsed.Close &&
					outer.Buffered() == 0 && bodyReader.Buffered() == 0 &&
					stop() && ctx.Err() == nil && conn.SetDeadline(time.Time{}) == nil {
					g.pool.put(key, conn)
					retained = true
				}
				if issue != nil {
					_ = g.respond(pull, nil, issue, sample)
				} else {
					_ = g.respond(pull, report, nil, sample)
				}
				return
			}
			chunk := make([]byte, pull.MaxBytes)
			n, err := 0, tail
			if err == nil {
				n, err = parsed.Body.Read(chunk)
			}
			tail = err
			done := errors.Is(err, io.EOF)
			var issue *fault
			if ctx.Err() != nil {
				issue = streamFailure(frame.Operation, ctx, ctx.Err(), "body")
			} else if n == 0 && err != nil && !done {
				issue = streamFailure(frame.Operation, ctx, err, "body")
			}
			g.mu.Lock()
			stream.pending = 0
			if done || issue != nil {
				delete(g.active, frame.ID)
			}
			g.mu.Unlock()
			var output any
			if issue == nil {
				output = getChunk{Chunk: chunk[:n], Done: done}
			}
			if g.respond(pull, output, issue, sample) != nil || done || issue != nil {
				return
			}
		}
	}
}

func readGetHead(reader *bufio.Reader, req *http.Request) (*http.Response, []responseHeader, *bufio.Reader, error) {
	for {
		block, err := readHead(reader)
		if err != nil {
			return nil, nil, nil, err
		}
		buffered := bufio.NewReader(io.MultiReader(bytes.NewReader(block), reader))
		parsed, err := http.ReadResponse(buffered, req)
		if err != nil {
			return nil, nil, nil, err
		}
		if parsed.StatusCode >= 100 && parsed.StatusCode < 200 && parsed.StatusCode != 101 {
			continue
		}
		if parsed.ProtoMajor != 1 || (parsed.ProtoMinor != 0 && parsed.ProtoMinor != 1) {
			return nil, nil, nil, errors.New("unsupported HTTP response protocol")
		}
		rows, err := preserveHeaders(block)
		if err != nil {
			return nil, nil, nil, err
		}
		if parsed.ProtoMinor == 0 {
			// net/http ignores Transfer-Encoding on HTTP/1.0. The native
			// client rejects it for statuses that can carry a body.
			if parsed.StatusCode >= 200 && parsed.StatusCode != http.StatusNoContent && parsed.StatusCode != http.StatusNotModified {
				for _, row := range rows {
					if row.Key == "transfer-encoding" {
						return nil, nil, nil, errHTTP10TransferEncoding
					}
				}
			}
			parsed.Close = true
		}
		if parsed.StatusCode == http.StatusSwitchingProtocols {
			parsed.Close = true
		}
		return parsed, rows, buffered, nil
	}
}

func streamFailure(operation string, ctx context.Context, err error, phase string) *fault {
	if ctx.Err() == nil && errors.Is(err, errHTTP10TransferEncoding) {
		return &fault{Code: "upstream", Detail: operation + "_http10_transfer_encoding"}
	}
	return streamFault(operation, failed(ctx, err, phase))
}

func streamFault(operation string, issue *fault) *fault {
	issue.Detail = operation + "_" + strings.TrimPrefix(issue.Detail, "head_")
	return issue
}
