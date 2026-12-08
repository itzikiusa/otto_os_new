// Package redisworker bridges Otto's dbviewer model.Driver boundary to an
// already-built installed otto-plugin-connectors --redis-driver Go worker over
// private NDJSON stdin/stdout pipes. It carries zero Redis client dependencies,
// spawns lazily only after host authorization passes, verifies the executable
// path and optional SHA-256 digest before spawning, passes resolved credentials
// exclusively over the private stdin pipe, and reaps the child cleanly on Close.
package redisworker

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"otto/internal/core"
	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/completion"
	"otto/internal/dbdrivers/defaults"
	"otto/internal/dbdrivers/exporter"
	"otto/internal/dbdrivers/model"
	"otto/internal/telemetry"
)

const (
	protocolVersion = 1
	maxFrameBytes   = 16 * 1024 * 1024
)

// Process abstracts one launched --redis-driver worker subprocess (or an
// in-memory test pipe pair) so the transport stays deterministic and testable.
type Process interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Kill() error
	Wait() error
}

// Starter launches a --redis-driver worker for executable. Nil uses os/exec.
type Starter func(executable string) (Process, error)

// Options configures the installed Redis worker driver boundary.
type Options struct {
	Executable     string
	ExpectedSHA256 string
	Start          Starter
}

type wireConfig struct {
	Host     string                     `json:"host"`
	Port     uint16                     `json:"port"`
	User     *string                    `json:"user"`
	Password *string                    `json:"password"`
	Database *string                    `json:"database"`
	TLS      dbconfig.TLSConfig         `json:"tls"`
	Params   map[string]json.RawMessage `json:"params"`
}

func toWireConfig(cfg model.Config) *wireConfig {
	return &wireConfig{
		Host:     cfg.Host,
		Port:     cfg.Port,
		User:     cfg.User,
		Password: cfg.Password,
		Database: cfg.Database,
		TLS:      cfg.TLS,
		Params:   cfg.Params,
	}
}

type wireRequest struct {
	Version    int                      `json:"version"`
	ID         uint64                   `json:"id"`
	Operation  string                   `json:"operation"`
	Config     *wireConfig              `json:"config,omitempty"`
	Path       string                   `json:"path,omitempty"`
	Filter     *string                  `json:"filter,omitempty"`
	Object     string                   `json:"object,omitempty"`
	Limit      int                      `json:"limit,omitempty"`
	Query      *model.QueryRequest      `json:"query,omitempty"`
	Completion *model.CompletionContext `json:"completion,omitempty"`
	IdleMillis *uint64                  `json:"idle_millis,omitempty"`
	Telemetry  *wireTrace               `json:"telemetry,omitempty"`
}

type wireTrace struct {
	Traceparent string `json:"traceparent"`
}

type wireError struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

type wireResponse struct {
	Version   int             `json:"version"`
	ID        uint64          `json:"id"`
	Output    json.RawMessage `json:"output,omitempty"`
	Error     *wireError      `json:"error,omitempty"`
	Telemetry json.RawMessage `json:"telemetry,omitempty"`
}

type osProcess struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
}

func (p *osProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *osProcess) Stdout() io.ReadCloser { return p.stdout }
func (p *osProcess) Kill() error {
	if p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Kill()
	}
	return nil
}
func (p *osProcess) Wait() error { return p.cmd.Wait() }

func startOSWorker(executable string) (Process, error) {
	cmd := exec.Command(executable, "--redis-driver")
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	return &osProcess{cmd: cmd, stdin: stdin, stdout: stdout}, nil
}

func verifyExecutable(path, expectedSHA string) error {
	if path == "" || !filepath.IsAbs(path) {
		return core.Error{Kind: core.Invalid, Detail: "installed Redis worker path must be absolute"}
	}
	info, err := os.Stat(path)
	if err != nil {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("installed Redis worker unavailable: %v", err)}
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return core.Error{Kind: core.Invalid, Detail: "installed Redis worker must be an executable regular file"}
	}
	expected := strings.ToLower(strings.TrimSpace(expectedSHA))
	if expected == "" {
		return nil
	}
	fh, err := os.Open(path)
	if err != nil {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("installed Redis worker unreadable: %v", err)}
	}
	defer fh.Close()
	h := sha256.New()
	if _, err := io.Copy(h, fh); err != nil {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("installed Redis worker digest read failed: %v", err)}
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != expected {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("installed Redis worker SHA-256 mismatch: got %s want %s", got, expected)}
	}
	return nil
}

func decodeWorkerError(we *wireError) error {
	if we == nil {
		return nil
	}
	kind := core.Upstream
	switch we.Code {
	case "invalid":
		kind = core.Invalid
	case "forbidden":
		kind = core.Forbidden
	case "not_found":
		kind = core.NotFound
	case "conflict":
		kind = core.Conflict
	case "unauthorized":
		kind = core.Unauthorized
	case "payload_too_large":
		kind = core.PayloadTooLarge
	case "internal":
		kind = core.Internal
	}
	return core.Error{Kind: kind, Detail: we.Detail}
}

type workerSession struct {
	proc    Process
	writeMu sync.Mutex
	pendMu  sync.Mutex
	pending map[uint64]chan wireResponse
	done    chan struct{}
	readErr error
}

func newWorkerSession(proc Process) *workerSession {
	s := &workerSession{
		proc:    proc,
		pending: make(map[uint64]chan wireResponse),
		done:    make(chan struct{}),
	}
	go s.readLoop()
	return s
}

func (s *workerSession) readLoop() {
	defer close(s.done)
	scanner := bufio.NewScanner(s.proc.Stdout())
	scanner.Buffer(make([]byte, 4096), maxFrameBytes)
	for scanner.Scan() {
		var resp wireResponse
		if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
			s.readErr = fmt.Errorf("malformed Redis worker response: %w", err)
			break
		}
		s.pendMu.Lock()
		ch := s.pending[resp.ID]
		delete(s.pending, resp.ID)
		s.pendMu.Unlock()
		if ch != nil {
			ch <- resp
		}
	}
	if s.readErr == nil {
		s.readErr = scanner.Err()
	}
	s.pendMu.Lock()
	for id, ch := range s.pending {
		delete(s.pending, id)
		close(ch)
	}
	s.pendMu.Unlock()
}

func (s *workerSession) sendFrame(req wireRequest) error {
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if len(raw) >= maxFrameBytes {
		return core.Error{Kind: core.PayloadTooLarge, Detail: "Redis worker request exceeds transport limit"}
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.proc.Stdin().Write(append(raw, '\n'))
	return err
}

func (s *workerSession) stop() error {
	s.writeMu.Lock()
	_ = s.proc.Stdin().Close()
	s.writeMu.Unlock()

	waitDone := make(chan error, 1)
	go func() { waitDone <- s.proc.Wait() }()
	select {
	case err := <-waitDone:
		<-s.done
		return err
	case <-time.After(3 * time.Second):
		_ = s.proc.Kill()
		err := <-waitDone
		<-s.done
		return err
	}
}

// Driver implements model.Driver by delegating Redis operations to an installed
// otto-plugin-connectors --redis-driver subprocess.
type Driver struct {
	defaults.Base
	opts    Options
	nextID  atomic.Uint64
	mu      sync.Mutex
	closed  bool
	session *workerSession
}

var _ model.Driver = (*Driver)(nil)

func New(opts Options) (*Driver, error) {
	if opts.Start == nil && (opts.Executable == "" || !filepath.IsAbs(opts.Executable)) {
		return nil, core.Error{Kind: core.Invalid, Detail: "installed Redis worker path must be absolute"}
	}
	d := &Driver{opts: opts}
	base, err := defaults.New(d, defaults.Options{
		WriteBuffered:      exporter.WriteBuffered,
		ExportToPath:       exporter.ExportToPath,
		AssembleCompletion: completion.AssembleDefault,
	})
	if err != nil {
		return nil, err
	}
	d.Base = base
	return d, nil
}

func (d *Driver) Engine() model.Engine { return model.Redis }

func (d *Driver) Capabilities() model.Capabilities {
	return model.Capabilities{
		Engine:         model.Redis,
		MultiStatement: true,
		DefaultPort:    6379,
		SchemaLevels:   []string{"Database", "Namespace", "Key"},
		QueryLanguage:  "redis",
	}
}

func (d *Driver) ensureSession() (*workerSession, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, core.Error{Kind: core.Conflict, Detail: "installed Redis worker shut down"}
	}
	if d.session != nil {
		select {
		case <-d.session.done:
			d.session = nil
		default:
			return d.session, nil
		}
	}
	start := d.opts.Start
	if start == nil {
		if err := verifyExecutable(d.opts.Executable, d.opts.ExpectedSHA256); err != nil {
			return nil, err
		}
		start = startOSWorker
	} else if d.opts.ExpectedSHA256 != "" {
		if err := verifyExecutable(d.opts.Executable, d.opts.ExpectedSHA256); err != nil {
			return nil, err
		}
	}
	proc, err := start(d.opts.Executable)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("installed Redis worker launch failed: %v", err)}
	}
	d.session = newWorkerSession(proc)
	return d.session, nil
}

func (d *Driver) invoke(ctx context.Context, req wireRequest, dst any) error {
	sess, err := d.ensureSession()
	if err != nil {
		return err
	}
	id := d.nextID.Add(1)
	req.Version = protocolVersion
	req.ID = id
	ch := make(chan wireResponse, 1)

	sess.pendMu.Lock()
	select {
	case <-sess.done:
		sess.pendMu.Unlock()
		return core.Error{Kind: core.Upstream, Detail: "installed Redis worker closed before dispatch"}
	default:
		sess.pending[id] = ch
	}
	sess.pendMu.Unlock()

	var record func(uint64, string)
	if req.Operation == "run" {
		var parent string
		parent, record = telemetry.BeginWorkerSpan(ctx, "plugin.connectors.redis.query")
		if record != nil {
			req.Telemetry = &wireTrace{Traceparent: parent}
		}
	}
	if err := sess.sendFrame(req); err != nil {
		sess.pendMu.Lock()
		delete(sess.pending, id)
		sess.pendMu.Unlock()
		return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("installed Redis worker write failed: %v", err)}
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			if sess.readErr != nil {
				return core.Error{Kind: core.Upstream, Detail: sess.readErr.Error()}
			}
			return core.Error{Kind: core.Upstream, Detail: "installed Redis worker exited unexpectedly"}
		}
		if resp.Error != nil {
			recordQueryMeasurement(record, resp.Telemetry, "error")
			return decodeWorkerError(resp.Error)
		}
		if dst != nil && len(resp.Output) > 0 {
			if err := json.Unmarshal(resp.Output, dst); err != nil {
				return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("invalid Redis worker output: %v", err)}
			}
		}
		recordQueryMeasurement(record, resp.Telemetry, "ok")
		return nil
	case <-ctx.Done():
		_ = sess.sendFrame(wireRequest{Version: protocolVersion, ID: id, Operation: "cancel"})
		sess.pendMu.Lock()
		delete(sess.pending, id)
		sess.pendMu.Unlock()
		return ctx.Err()
	}
}

func recordQueryMeasurement(record func(uint64, string), raw json.RawMessage, outcome string) {
	if record == nil || len(raw) == 0 || len(raw) > 128 {
		return
	}
	var measurement struct {
		DurationNS uint64 `json:"duration_ns"`
		Outcome    string `json:"outcome"`
	}
	if json.Unmarshal(raw, &measurement) == nil && measurement.Outcome == outcome {
		record(measurement.DurationNS, outcome)
	}
}

func (d *Driver) Test(ctx context.Context, cfg model.Config) (model.TestResult, error) {
	return model.RunWithLifecycle(ctx, cfg, func(run context.Context) (model.TestResult, error) {
		var out model.TestResult
		err := d.invoke(run, wireRequest{Operation: "test", Config: toWireConfig(cfg)}, &out)
		return out, err
	})
}

func (d *Driver) SchemaRoot(ctx context.Context, cfg model.Config) ([]model.SchemaNode, error) {
	return model.RunWithLifecycle(ctx, cfg, func(run context.Context) ([]model.SchemaNode, error) {
		var out struct {
			Nodes         []model.SchemaNode `json:"nodes"`
			ServerVersion *string            `json:"server_version"`
		}
		if err := d.invoke(run, wireRequest{Operation: "schema_root", Config: toWireConfig(cfg)}, &out); err != nil {
			return nil, err
		}
		if out.Nodes == nil {
			return []model.SchemaNode{}, nil
		}
		return out.Nodes, nil
	})
}

func (d *Driver) SchemaChildren(ctx context.Context, cfg model.Config, parent model.NodePath, filter *string) ([]model.SchemaNode, error) {
	return model.RunWithLifecycle(ctx, cfg, func(run context.Context) ([]model.SchemaNode, error) {
		var out []model.SchemaNode
		if err := d.invoke(run, wireRequest{Operation: "schema_children", Config: toWireConfig(cfg), Path: parent.ID(), Filter: filter}, &out); err != nil {
			return nil, err
		}
		if out == nil {
			return []model.SchemaNode{}, nil
		}
		return out, nil
	})
}

func (d *Driver) ObjectDetail(ctx context.Context, cfg model.Config, path model.NodePath) (model.ObjectDetail, error) {
	return model.RunWithLifecycle(ctx, cfg, func(run context.Context) (model.ObjectDetail, error) {
		var out model.ObjectDetail
		err := d.invoke(run, wireRequest{Operation: "object_detail", Config: toWireConfig(cfg), Path: path.ID()}, &out)
		return out, err
	})
}

func (d *Driver) Run(ctx context.Context, cfg model.Config, req model.QueryRequest) (model.QueryResult, error) {
	return model.RunWithLifecycle(ctx, cfg, func(run context.Context) (model.QueryResult, error) {
		q := req
		var out model.QueryResult
		err := d.invoke(run, wireRequest{Operation: "run", Config: toWireConfig(cfg), Query: &q}, &out)
		return out, err
	})
}

func (d *Driver) Completion(ctx context.Context, cfg model.Config, req model.CompletionContext) (model.CompletionResponse, error) {
	return model.RunWithLifecycle(ctx, cfg, func(run context.Context) (model.CompletionResponse, error) {
		c := req
		var out model.CompletionResponse
		err := d.invoke(run, wireRequest{Operation: "completion", Config: toWireConfig(cfg), Completion: &c}, &out)
		return out, err
	})
}

func (d *Driver) Detach(_ string) model.Driver { return d }

func (d *Driver) Close(_ context.Context, _ string) {}

func (d *Driver) EvictIdle(ctx context.Context, idle time.Duration) int {
	d.mu.Lock()
	active := d.session != nil && !d.closed
	d.mu.Unlock()
	if !active || idle < 0 {
		return 0
	}
	ms := uint64(idle / time.Millisecond)
	var count int
	if err := d.invoke(ctx, wireRequest{Operation: "evict_idle", IdleMillis: &ms}, &count); err != nil {
		return 0
	}
	return count
}

// Shutdown closes the installed worker stdin pipe and reaps the subprocess.
func (d *Driver) Shutdown() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	sess := d.session
	d.session = nil
	d.mu.Unlock()
	if sess == nil {
		return nil
	}
	return sess.stop()
}
