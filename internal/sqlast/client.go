package sqlast

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var ErrClosed = errors.New("SQL parser client closed")
var ErrQueueFull = errors.New("SQL parser request queue full")

type Worker interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Kill() error
	Wait() error
}
type WorkerStarter func(context.Context, string) (Worker, error)

// RequestTimeout must be chosen explicitly by the caller.
// No experimental expansion measurement silently becomes a production limit.
type ClientOptions struct {
	Executable     string
	RequestTimeout time.Duration
	IdleTimeout    time.Duration
	QueueCapacity  int
	Start          WorkerStarter
}
type Client struct {
	options ClientOptions
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	jobs    chan clientJob
	once    sync.Once
	queueMu sync.Mutex
}
type clientJob struct {
	validate func(json.RawMessage) error
	ctx      context.Context
	request  map[string]any
	reply    chan exchangeResult
}
type exchangeResult struct {
	response Response
	err      error
}
type runningWorker struct {
	worker Worker
	done   chan error
}

func NewClient(options ClientOptions) (*Client, error) {
	if !filepath.IsAbs(options.Executable) || options.RequestTimeout <= 0 || options.IdleTimeout <= 0 || options.QueueCapacity < 1 {
		return nil, ErrProtocol
	}
	if options.Start == nil {
		options.Start = startWorker
	}
	ctx, cancel := context.WithCancel(context.Background())
	client := &Client{options: options, ctx: ctx, cancel: cancel, done: make(chan struct{}), jobs: make(chan clientJob, options.QueueCapacity)}
	go client.run()
	return client, nil
}
func (client *Client) Close() error {
	if client == nil {
		return nil
	}
	client.once.Do(func() { client.queueMu.Lock(); client.cancel(); client.queueMu.Unlock() })
	<-client.done
	return nil
}
func (client *Client) call(ctx context.Context, request map[string]any, validate func(json.RawMessage) error) (Response, error) {
	if ctx == nil {
		return Response{}, ErrProtocol
	}
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	if client.ctx.Err() != nil {
		return Response{}, ErrClosed
	}
	ctx, cancel := context.WithTimeout(ctx, client.options.RequestTimeout)
	defer cancel()
	job := clientJob{ctx: ctx, request: request, validate: validate, reply: make(chan exchangeResult, 1)}
	client.queueMu.Lock()
	if client.ctx.Err() != nil {
		client.queueMu.Unlock()
		return Response{}, ErrClosed
	}
	queued := false
	select {
	case client.jobs <- job:
		queued = true
	default:
	}
	client.queueMu.Unlock()
	if !queued {
		return Response{}, ErrQueueFull
	}
	select {
	case <-ctx.Done():
		return Response{}, ctx.Err()
	case <-client.ctx.Done():
		return Response{}, ErrClosed
	case result := <-job.reply:
		if result.err != nil {
			return Response{}, result.err
		}
		if result.response.Error != nil {
			return result.response, result.response.Error
		}
		return result.response, nil
	}
}
func (client *Client) Parse(ctx context.Context, dialect Dialect, sql string) (*Document, error) {
	if !dialect.Valid() {
		return nil, ErrProtocol
	}
	if !utf8.ValidString(sql) {
		return nil, ErrProtocol
	}
	var document *Document
	_, err := client.call(ctx, map[string]any{"op": "parse", "dialect": dialect, "sql": sql}, func(raw json.RawMessage) error { var err error; document, err = DecodeDocument(raw); return err })
	if err != nil {
		return nil, err
	}
	return document, nil
}
func (client *Client) Tokenize(ctx context.Context, request TokenizeRequest) (*Tokens, error) {
	if !request.Dialect.Valid() {
		return nil, ErrProtocol
	}
	if !utf8.ValidString(request.SQL) {
		return nil, ErrProtocol
	}
	var tokens Tokens
	_, err := client.call(ctx, map[string]any{"op": "tokenize", "dialect": request.Dialect, "sql": request.SQL, "options": TokenizeOptions{Unescape: request.Unescape, RetainPartial: request.RetainPartial}}, func(raw json.RawMessage) error {
		if json.Unmarshal(raw, &tokens) != nil || tokens.ParserVersion != ParserVersion || tokens.Tokens == nil {
			return ErrProtocol
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &tokens, nil
}
func (client *Client) Format(ctx context.Context, request FormatRequest) (string, error) {
	switch request.Category {
	case "expr", "value", "binary_operator", "object_name", "data_type":
	default:
		return "", ErrProtocol
	}
	if request.Style != "debug" && request.Style != "display" || !json.Valid(request.Node) {
		return "", ErrProtocol
	}
	var result struct {
		Text *string `json:"text"`
	}
	_, err := client.call(ctx, map[string]any{"op": "format", "category": request.Category, "style": request.Style, "node": request.Node}, func(raw json.RawMessage) error {
		if json.Unmarshal(raw, &result) != nil || result.Text == nil {
			return ErrProtocol
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return *result.Text, nil
}
func stopWorker(worker *runningWorker) {
	if worker == nil {
		return
	}
	worker.worker.Kill()
	worker.worker.Stdin().Close()
	worker.worker.Stdout().Close()
	<-worker.done
}
func (client *Client) exchange(ctx context.Context, worker *runningWorker, request map[string]any, id uint64) exchangeResult {
	request["protocol"] = ProtocolVersion
	request["id"] = id
	var body io.Reader
	switch request["op"] {
	case "html_extract", "html_select", "html_check_selector", "html_markdown":
		raw, ok := request["html_body"].(json.RawMessage)
		if !ok || !json.Valid(raw) {
			return exchangeResult{err: ErrProtocol}
		}
		body = bytes.NewReader(raw)
		delete(request, "html_body")
	case "regex_is_match":
		haystack, ok := request["haystack"].(string)
		if !ok {
			return exchangeResult{err: ErrProtocol}
		}
		body = strings.NewReader(haystack)
		delete(request, "haystack")
	case "parse", "tokenize":
		sql, ok := request["sql"].(string)
		if !ok {
			return exchangeResult{err: ErrProtocol}
		}
		body = strings.NewReader(sql)
		delete(request, "sql")
	case "format":
		node, ok := request["node"].(json.RawMessage)
		if !ok {
			return exchangeResult{err: ErrProtocol}
		}
		body = bytes.NewReader(node)
		delete(request, "node")
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return exchangeResult{err: ErrProtocol}
	}
	done := make(chan exchangeResult, 1)
	go func() {
		if err := WriteFrame(worker.worker.Stdin(), raw, MaxChunkBytes); err != nil {
			done <- exchangeResult{err: err}
			return
		}
		if body != nil {
			if err := WriteChunks(worker.worker.Stdin(), body, MaxChunkBytes); err != nil {
				done <- exchangeResult{err: err}
				return
			}
		}
		response, err := readResponse(worker.worker.Stdout(), id)
		done <- exchangeResult{response: response, err: err}
	}()
	select {
	case <-client.ctx.Done():
		return exchangeResult{err: ErrClosed}
	case <-ctx.Done():
		return exchangeResult{err: ctx.Err()}
	case result := <-done:
		return result
	}
}
func (client *Client) run() {
	defer close(client.done)
	defer func() {
		for {
			select {
			case job := <-client.jobs:
				job.reply <- exchangeResult{err: ErrClosed}
			default:
				return
			}
		}
	}()
	var worker *runningWorker
	var next uint64
	timer := time.NewTimer(client.options.IdleTimeout)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()
	resetIdle := func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		if worker != nil {
			timer.Reset(client.options.IdleTimeout)
		}
	}
	defer func() { stopWorker(worker) }()
	for {
		select {
		case <-client.ctx.Done():
			return
		case <-timer.C:
			stopWorker(worker)
			worker = nil
		case job := <-client.jobs:
			if err := job.ctx.Err(); err != nil {
				job.reply <- exchangeResult{err: err}
				continue
			}
			// A select may dequeue work even when Close is ready. Recheck
			// after the request context, before creating a replacement worker.
			if client.ctx.Err() != nil {
				job.reply <- exchangeResult{err: ErrClosed}
				return
			}
			if worker == nil {
				child, err := client.options.Start(job.ctx, client.options.Executable)
				if err != nil {
					job.reply <- exchangeResult{err: err}
					continue
				}
				worker = &runningWorker{worker: child, done: make(chan error, 1)}
				go func(w *runningWorker) { w.done <- w.worker.Wait() }(worker)
				next++
				hello := client.exchange(job.ctx, worker, map[string]any{"op": "hello"}, next)
				var version struct {
					Version string `json:"parser_version"`
				}
				if hello.err == nil && (hello.response.Error != nil || json.Unmarshal(hello.response.Result, &version) != nil || version.Version != ParserVersion) {
					hello.err = ErrProtocol
				}
				if hello.err != nil {
					stopWorker(worker)
					worker = nil
					job.reply <- hello
					continue
				}
			}
			next++
			result := client.exchange(job.ctx, worker, job.request, next)
			if result.err == nil && result.response.Error == nil && job.validate != nil {
				result.err = job.validate(result.response.Result)
			}
			if err := job.ctx.Err(); err != nil {
				result.err = err
			}
			if result.err != nil || result.response.Error != nil && (result.response.Error.Kind == "protocol" || result.response.Error.Kind == "panic") {
				stopWorker(worker)
				worker = nil
			}
			resetIdle()
			job.reply <- result
		}
	}
}

type osWorker struct {
	command *exec.Cmd
	input   io.WriteCloser
	output  io.ReadCloser
}

func (w *osWorker) Stdin() io.WriteCloser { return w.input }
func (w *osWorker) Stdout() io.ReadCloser { return w.output }
func (w *osWorker) Kill() error           { return w.command.Process.Kill() }
func (w *osWorker) Wait() error           { return w.command.Wait() }
func startWorker(ctx context.Context, path string) (Worker, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	command := exec.Command(path)
	command.Env = []string{}
	command.Stderr = io.Discard
	command.WaitDelay = 2 * time.Second
	input, err := command.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := command.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	if err := command.Start(); err != nil {
		input.Close()
		output.Close()
		return nil, err
	}
	return &osWorker{command: command, input: input, output: output}, nil
}
