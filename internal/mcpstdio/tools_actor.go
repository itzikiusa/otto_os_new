package mcpstdio

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"otto/internal/mcp/outward"
	"otto/internal/mcp/valuejson"
	"otto/internal/orderedjson"
)

// ToolsIO borrows process IO, with explicit trusted-owner cancellation. Each
// callback must be idempotent and unblock its operation even when concurrently
// entering Read/Write. RunTools joins every task before returning; ordinary EOF
// never calls these callbacks or implicitly closes borrowed handles.
type ToolsIO struct {
	Reader         io.Reader
	Writer         io.Writer
	InterruptRead  func()
	InterruptWrite func()
}

func RunTools(ctx context.Context, protocol ToolsIO, options Options) error {
	if ctx == nil || protocol.Reader == nil || protocol.Writer == nil || protocol.InterruptRead == nil || protocol.InterruptWrite == nil {
		return errors.New("MCP tools requires context, protocol IO and explicit read/write interruption")
	}
	if err := options.validate(); err != nil {
		return err
	}
	creds, err := loadCredentials(options)
	if err != nil {
		return err
	}
	base := creds.base
	if base == nil {
		value, err := options.FallbackBase()
		if err != nil {
			return err
		}
		base = &value
	}
	client, cleanup, err := options.HTTPClient(ctx)
	if err != nil {
		return fmt.Errorf("build http client: %w", err)
	}
	if client == nil || cleanup == nil {
		if cleanup != nil {
			cleanup()
		}
		return errors.New("build http client: factory must return client and owned cleanup")
	}
	defer cleanup()
	c := newToolsContext(&toolsHTTP{client: client, base: *base, creds: creds}, options.Stderr)
	return c.serveTools(ctx, protocol, options.Version)
}

type toolsInput struct {
	kind  boundedLine
	bytes []byte
	err   error
}
type toolsOutput struct {
	mu     sync.Mutex
	items  []any
	closed bool
	wake   chan struct{}
}

func newToolsOutput() *toolsOutput { return &toolsOutput{wake: make(chan struct{}, 1)} }
func (q *toolsOutput) push(value any) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	q.items = append(q.items, value)
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return true
}
func (q *toolsOutput) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}
func (q *toolsOutput) discard() {
	q.mu.Lock()
	q.closed = true
	q.items = nil
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}
func (q *toolsOutput) pop(ctx context.Context) (any, bool) {
	for {
		if ctx.Err() != nil {
			return nil, false
		}
		q.mu.Lock()
		if len(q.items) > 0 {
			value := q.items[0]
			q.items[0] = nil
			q.items = q.items[1:]
			q.mu.Unlock()
			return value, true
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return nil, false
		}
		select {
		case <-q.wake:
		case <-ctx.Done():
			return nil, false
		}
	}
}
func toolsInline(message any) bool {
	switch serverString(message, "method") {
	case "initialize", "ping", "notifications/initialized", "initialized":
		return true
	}
	return false
}
func (c *toolsContext) serveTools(ctx context.Context, protocol ToolsIO, version string) error {
	callsCtx, abortCalls := context.WithCancel(ctx)
	defer abortCalls()
	readDemand := make(chan struct{})
	readResult := make(chan toolsInput)
	readerDone := make(chan struct{})
	// Read only on demand: the actor stops reading while its ninth call waits
	// for a source permit. No extra goroutine prefetches another 8MiB request.
	go func() {
		defer close(readerDone)
		reader := bufio.NewReader(protocol.Reader)
		var buffer []byte
		for range readDemand {
			kind, err := readBoundedLine(reader, &buffer, toolsMaxLineBytes)
			result := toolsInput{kind: kind, bytes: append([]byte(nil), buffer...), err: err}
			select {
			case readResult <- result:
			case <-ctx.Done():
				return
			}
			if err != nil || kind == boundedEOF {
				return
			}
		}
	}()
	queue := newToolsOutput()
	c.setNotify(queue.push)
	writeCtx, abortWriter := context.WithCancel(context.Background())
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for {
			value, ok := queue.pop(writeCtx)
			if !ok {
				return
			}
			if err := toolsWriteLine(protocol.Writer, value); err != nil {
				c.log("%s", err)
				queue.discard()
				return
			}
		}
	}()
	permits := make(chan struct{}, 8)
	var calls sync.WaitGroup
	var result error
	callDrainBudget := 6 * time.Second
readLoop:
	for {
		select {
		case readDemand <- struct{}{}:
		case <-ctx.Done():
			result = ctx.Err()
			break readLoop
		}
		var input toolsInput
		select {
		case input = <-readResult:
		case <-ctx.Done():
			result = ctx.Err()
			break readLoop
		}
		if input.err != nil {
			result = fmt.Errorf("read stdin: %w", input.err)
			break
		}
		if input.kind == boundedEOF {
			break
		}
		if input.kind == boundedTooLong {
			queue.push(serverRPCError(nil, -32700, fmt.Sprintf("parse error: request line exceeds %d bytes", toolsMaxLineBytes)))
			continue
		}
		if !utf8.Valid(input.bytes) {
			queue.push(serverRPCError(nil, -32700, "parse error: invalid UTF-8"))
			continue
		}
		line := strings.TrimSpace(string(input.bytes))
		if line == "" {
			continue
		}
		message, err := orderedjson.Decode([]byte(line))
		if err != nil {
			queue.push(serverRPCError(nil, -32700, "parse error: "+err.Error()))
			continue
		}
		if toolsInline(message) {
			response, err := c.handle(callsCtx, message, version)
			if err != nil {
				result = err
				break
			}
			if response != nil {
				queue.push(response)
			}
			continue
		}
		select {
		case permits <- struct{}{}:
		case <-ctx.Done():
			result = ctx.Err()
			break readLoop
		}
		// An accepted approval-capable call can legitimately wait 15 seconds
		// before its pending result. EOF must not cancel it at the read-only 6s
		// grace period. Use its already bounded invoke budget; owner cancellation
		// still wins and every task is joined before returning.
		params := serverValue(message, "params")
		name := serverString(params, "name")
		governed := name == toolsUIRequestControl || strings.HasPrefix(name, "mcp__")
		if spec, err := toolsNativeGovernedSpec(name); err == nil && spec != nil {
			governed = true
			full, _ := spec["name"].(string)
			short := strings.TrimPrefix(full, "otto.")
			if outward.ToolIsDangerous(short) || toolsIsUITool(full) {
				budget := 21*time.Second + outward.CallTimeout(short, serverValue(params, "arguments"))
				if budget > callDrainBudget {
					callDrainBudget = budget
				}
			}
		}
		calls.Add(1)
		go func(message any, governed bool) {
			defer calls.Done()
			defer func() { <-permits }()
			response, err := c.handle(callsCtx, message, version)
			if err != nil {
				if isSourceTaskDrop(err) {
					c.log("%s", err)
				}
				return
			}
			if callsCtx.Err() == nil && response != nil {
				queue.push(response)
				if governed && serverString(message, "method") == "tools/call" {
					failed, answered := serverValue(serverValue(response, "result"), "isError").(bool)
					if answered && !failed {
						c.recheckListing(callsCtx)
					}
				}
			}
		}(message, governed)
	}
	// The reader has either reached EOF/error or is waiting for a new demand;
	// only cancellation requires the owner's callback to unblock an active read.
	close(readDemand)
	if ctx.Err() != nil {
		protocol.InterruptRead()
	}
	<-readerDone
	callsDone := make(chan struct{})
	go func() { calls.Wait(); close(callsDone) }()
	callDrain := time.NewTimer(callDrainBudget)
	select {
	case <-callsDone:
	case <-ctx.Done():
		abortCalls()
	case <-callDrain.C:
		abortCalls()
	}
	callDrain.Stop()
	<-callsDone
	c.setNotify(nil)
	queue.close()
	writerDrain := time.NewTimer(2 * time.Second)
	select {
	case <-writerDone:
	case <-ctx.Done():
		abortWriter()
		protocol.InterruptWrite()
	case <-writerDrain.C:
		abortWriter()
		protocol.InterruptWrite()
	}
	writerDrain.Stop()
	<-writerDone
	abortWriter()
	c.drainAudit(ctx)
	return result
}

// The source AsyncWriteExt::write_all completes partial writes before flushing.
func toolsWriteLine(writer io.Writer, value any) error {
	raw, err := valuejson.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode response: %w", err)
	}
	raw = append(raw, '\n')
	for len(raw) > 0 {
		n, err := writer.Write(raw)
		if n < 0 || n > len(raw) {
			return fmt.Errorf("write stdout: invalid write count")
		}
		raw = raw[n:]
		if err != nil {
			return fmt.Errorf("write stdout: %w", err)
		}
		if n == 0 {
			return fmt.Errorf("write stdout: %w", io.ErrShortWrite)
		}
	}
	if flush, ok := writer.(interface{ Flush() error }); ok {
		if err := flush.Flush(); err != nil {
			return fmt.Errorf("flush stdout: %w", err)
		}
	}
	return nil
}
