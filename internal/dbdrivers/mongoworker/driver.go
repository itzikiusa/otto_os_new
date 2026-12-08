// Package mongoworker bridges Otto's saved MongoDB read operations
// (Run/RunTracked native read + query_cancel via supports/run/query_cancel/cancel)
// to an attested installed first-party otto-plugin-connectors --mongo-driver
// worker over private NDJSON v1 stdin/stdout pipes. It carries zero
// mongo-driver dependencies, keeps credential lookup, role/scope/write policy,
// SQL translation, scripts, SchemaNodeCounts, and remembered SQLite profiles
// host-owned, requires a mandatory attested SHA-256 before lazy spawn, and
// reaps the child cleanly on Shutdown.
package mongoworker

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"otto/internal/core"
	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

const (
	protocolVersion    = 1
	maxFrameBytes      = 16 * 1024 * 1024
	workerHandlePrefix = "mongoworker:"
	savedPoolOwnerKey  = "__otto_mongo_saved_pool_owner"
)

var errPoolNeverDispatched = errors.New("MongoDB saved pool never reached the worker")
var errSavedReadStopped = core.Error{Kind: core.Conflict, Detail: "query was stopped before it returned a result"}

// Process abstracts one launched --mongo-driver subprocess (or an in-memory
// test pipe pair) so tests run with zero external MongoDB provider.
type Process interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Kill() error
	Wait() error
}

// Starter launches a --mongo-driver worker for executable. Nil uses os/exec.
type Starter func(executable string) (Process, error)

// Options configures the attested installed MongoDB saved-read worker boundary.
type Options struct {
	Executable     string
	ExpectedSHA256 string
	Start          Starter
}

// wireConfig carries host-resolved MongoDB credentials exclusively on private stdin.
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
	params := cfg.Params
	if _, scoped := params[savedPoolOwnerKey]; scoped {
		params = maps.Clone(params)
		delete(params, savedPoolOwnerKey)
	}
	return &wireConfig{
		Host:     cfg.Host,
		Port:     cfg.Port,
		User:     cfg.User,
		Password: cfg.Password,
		Database: cfg.Database,
		TLS:      cfg.TLS,
		Params:   params,
	}
}

type wireRequest struct {
	Version     int                 `json:"version"`
	ID          uint64              `json:"id"`
	Operation   string              `json:"operation"`
	OperationID uint64              `json:"operation_id,omitempty"`
	Config      *wireConfig         `json:"config,omitempty"`
	Query       *model.QueryRequest `json:"query,omitempty"`
	PoolID      uint64              `json:"pool_id,omitempty"`
	pool        *savedReadPool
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
	PoolClose bool            `json:"pool_close,omitempty"`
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
	cmd := exec.Command(executable, "--mongo-driver")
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

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func verifyAttestedExecutable(path, expectedSHA string) error {
	if path == "" || !filepath.IsAbs(path) {
		return core.Error{Kind: core.Invalid, Detail: "installed MongoDB worker path must be absolute"}
	}
	expected := strings.ToLower(strings.TrimSpace(expectedSHA))
	if !isHexSHA256(expected) {
		return core.Error{Kind: core.Invalid, Detail: "installed MongoDB worker requires a mandatory attested SHA-256 digest"}
	}
	info, err := os.Stat(path)
	if err != nil {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("installed MongoDB worker unavailable: %v", err)}
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return core.Error{Kind: core.Invalid, Detail: "installed MongoDB worker must be an executable regular file"}
	}
	fh, err := os.Open(path)
	if err != nil {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("installed MongoDB worker unreadable: %v", err)}
	}
	defer fh.Close()
	h := sha256.New()
	if _, err := io.Copy(h, fh); err != nil {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("installed MongoDB worker digest read failed: %v", err)}
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != expected {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("installed MongoDB worker SHA-256 mismatch: got %s want %s", got, expected)}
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

func isReadOnlyExecution(cfg model.Config, req model.QueryRequest) bool {
	if req.ReadOnly {
		return true
	}
	raw, ok := cfg.Params["__read_only_execution"]
	if !ok {
		return false
	}
	var ro bool
	return json.Unmarshal(raw, &ro) == nil && ro
}

type workerSession struct {
	proc          Process
	writeMu       sync.Mutex
	poolCloseSlot chan struct{}
	pendMu        sync.Mutex
	pending       map[uint64]chan wireResponse
	done          chan struct{}
	readErr       error
	nextPool      uint64
	generation    uint64
	stopOnce      sync.Once
	stopErr       error
}

func newWorkerSession(proc Process) *workerSession {
	s := &workerSession{
		proc:          proc,
		pending:       make(map[uint64]chan wireResponse),
		done:          make(chan struct{}),
		poolCloseSlot: make(chan struct{}, 1),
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
			s.readErr = fmt.Errorf("malformed MongoDB worker response: %w", err)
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
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if pool := req.pool; pool != nil && req.Operation == "pool_close" {
		req.PoolID = pool.id.Load()
		if req.PoolID == 0 {
			return errPoolNeverDispatched
		}
	} else if pool != nil {
		if pool.retired.Load() {
			return core.Error{Kind: core.Conflict, Detail: "MongoDB saved pool is closed"}
		}
		req.PoolID = pool.id.Load()
		if req.PoolID == 0 {
			s.nextPool++
			req.PoolID = s.nextPool
			pool.id.Store(req.PoolID)
		}
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if len(raw) >= maxFrameBytes {
		return core.Error{Kind: core.PayloadTooLarge, Detail: "MongoDB worker request exceeds transport limit"}
	}
	_, err = s.proc.Stdin().Write(append(raw, '\n'))
	return err
}

func (s *workerSession) stop() error {
	s.stopOnce.Do(func() { s.stopErr = s.stopProcess() })
	return s.stopErr
}

func (s *workerSession) stopProcess() error {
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

// Driver wraps a host MongoDB model.Driver (keeping writes, scripts, SQL
// translation, SchemaNodeCounts, and host authority owned by the host) while
// delegating supported saved MongoDB read operations to an attested installed
// --mongo-driver subprocess.
type Driver struct {
	model.Driver
	opts        Options
	nextID      atomic.Uint64
	nextOp      atomic.Uint64
	mu          sync.Mutex
	closed      bool
	session     *workerSession
	reads       map[uint64]trackedRead
	pools       map[string]*savedReadPool
	nextSession uint64
}

type trackedRead struct {
	id      uint64
	key     string
	stop    context.CancelFunc
	done    chan struct{}
	session *workerSession
}

type savedReadPool struct {
	session *workerSession
	id      atomic.Uint64
	retired atomic.Bool
}

// BindSavedPoolOwner records the resolver's authorized saved-connection owner.
// The host cache key uses it, while only the child-local generation goes on IPC.
func (d *Driver) BindSavedPoolOwner(cfg model.Config, owner string) model.Config {
	cfg.Params = maps.Clone(cfg.Params)
	if cfg.Params == nil {
		cfg.Params = make(map[string]json.RawMessage)
	}
	cfg.Params[savedPoolOwnerKey], _ = json.Marshal(owner)
	return cfg
}

var (
	_ model.Driver            = (*Driver)(nil)
	_ model.SchemaNodeCounter = (*Driver)(nil)
)

func New(base model.Driver, opts Options) (*Driver, error) {
	if base == nil || base.Engine() != model.Mongodb {
		return nil, core.Error{Kind: core.Invalid, Detail: "MongoDB read worker requires a host MongoDB driver"}
	}
	if opts.Start == nil {
		if opts.Executable == "" || !filepath.IsAbs(opts.Executable) {
			return nil, core.Error{Kind: core.Invalid, Detail: "installed MongoDB worker path must be absolute"}
		}
		if !isHexSHA256(strings.ToLower(strings.TrimSpace(opts.ExpectedSHA256))) {
			return nil, core.Error{Kind: core.Invalid, Detail: "installed MongoDB worker requires a mandatory attested SHA-256 digest"}
		}
	}
	return &Driver{Driver: base, opts: opts}, nil
}

func (d *Driver) ensureSession() (*workerSession, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, core.Error{Kind: core.Conflict, Detail: "installed MongoDB worker shut down"}
	}
	if d.session != nil {
		select {
		case <-d.session.done:
			ended := d.session
			go func() { _ = ended.stop() }()
			d.session = nil
			d.pools = nil
		default:
			return d.session, nil
		}
	}
	start := d.opts.Start
	if start == nil {
		if err := verifyAttestedExecutable(d.opts.Executable, d.opts.ExpectedSHA256); err != nil {
			return nil, err
		}
		start = startOSWorker
	} else if d.opts.ExpectedSHA256 != "" {
		if err := verifyAttestedExecutable(d.opts.Executable, d.opts.ExpectedSHA256); err != nil {
			return nil, err
		}
	}
	proc, err := start(d.opts.Executable)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("installed MongoDB worker launch failed: %v", err)}
	}
	d.session = newWorkerSession(proc)
	d.nextSession++
	d.session.generation = d.nextSession
	return d.session, nil
}

func (d *Driver) invoke(ctx context.Context, sess *workerSession, req wireRequest, dst any, poolClose *bool) error {
	if err := ctx.Err(); err != nil {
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
		return core.Error{Kind: core.Upstream, Detail: "installed MongoDB worker closed before dispatch"}
	default:
		sess.pending[id] = ch
	}
	sess.pendMu.Unlock()

	if err := sess.sendFrame(req); err != nil {
		sess.pendMu.Lock()
		delete(sess.pending, id)
		sess.pendMu.Unlock()
		if errors.Is(err, errPoolNeverDispatched) {
			return nil
		}
		var failure core.Error
		if errors.As(err, &failure) && failure.Kind == core.Conflict {
			return failure
		}
		return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("installed MongoDB worker write failed: %v", err)}
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			if sess.readErr != nil {
				return core.Error{Kind: core.Upstream, Detail: sess.readErr.Error()}
			}
			return core.Error{Kind: core.Upstream, Detail: "installed MongoDB worker exited unexpectedly"}
		}
		if resp.Error != nil {
			return decodeWorkerError(resp.Error)
		}
		if poolClose != nil {
			*poolClose = resp.PoolClose
		}
		if dst != nil && len(resp.Output) > 0 {
			if err := json.Unmarshal(resp.Output, dst); err != nil {
				return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("invalid MongoDB worker output: %v", err)}
			}
		}
		return nil
	case <-ctx.Done():
		_ = sess.sendFrame(wireRequest{Version: protocolVersion, ID: id, Operation: "cancel"})
		sess.pendMu.Lock()
		delete(sess.pending, id)
		sess.pendMu.Unlock()
		return ctx.Err()
	}
}

func (d *Driver) Run(ctx context.Context, cfg model.Config, req model.QueryRequest) (model.QueryResult, error) {
	return d.RunTracked(ctx, cfg, req, &model.CancelToken{})
}

func (d *Driver) RunTracked(ctx context.Context, cfg model.Config, req model.QueryRequest, token *model.CancelToken) (model.QueryResult, error) {
	// Keep non-read-only queries, scripts, and unsupported shell/SQL forms on the host driver.
	if !isReadOnlyExecution(cfg, req) {
		return d.Driver.RunTracked(ctx, cfg, req, token)
	}
	q := req
	q.ReadOnly = true
	return model.RunWithLifecycle(ctx, cfg, func(run context.Context) (result model.QueryResult, err error) {
		if err := run.Err(); err != nil {
			return model.QueryResult{}, err
		}
		sess, err := d.ensureSession()
		if err != nil {
			return model.QueryResult{}, err
		}
		opID := d.nextOp.Add(1)
		readCtx, stop := context.WithCancelCause(run)
		read := trackedRead{id: opID, key: cfg.CacheKey(), stop: func() { stop(errSavedReadStopped) },
			done: make(chan struct{}), session: sess}
		d.mu.Lock()
		if d.reads == nil {
			d.reads = make(map[uint64]trackedRead)
		}
		d.reads[opID] = read
		d.mu.Unlock()
		defer func() {
			if errors.Is(err, context.Canceled) && errors.Is(context.Cause(readCtx), errSavedReadStopped) {
				err = errSavedReadStopped
			}
			stop(nil)
			d.mu.Lock()
			delete(d.reads, opID)
			close(read.done)
			d.mu.Unlock()
		}()

		var supported, poolClose bool
		if err := d.invoke(readCtx, sess, wireRequest{Operation: "supports", Query: &q}, &supported, &poolClose); err != nil {
			return model.QueryResult{}, err
		}
		d.mu.Lock()
		if err := readCtx.Err(); err != nil {
			d.mu.Unlock()
			return model.QueryResult{}, err
		}
		if d.session != sess || d.closed {
			d.mu.Unlock()
			return model.QueryResult{}, core.Error{Kind: core.Conflict, Detail: "MongoDB worker session changed before dispatch"}
		}
		var pool *savedReadPool
		if _, saved := cfg.Params[savedPoolOwnerKey]; poolClose && saved && supported {
			pool = d.pools[read.key]
			if pool == nil {
				pool = &savedReadPool{session: sess}
				if d.pools == nil {
					d.pools = make(map[string]*savedReadPool)
				}
				d.pools[read.key] = pool
			}
		}
		d.mu.Unlock()
		if !supported {
			return d.Driver.RunTracked(readCtx, cfg, req, token)
		}
		token.Set(model.QueryHandle{
			Kind: model.MongoComment,
			ID:   opID,
			Text: fmt.Sprintf("%s%d", workerHandlePrefix, sess.generation),
		})
		var out model.QueryResult
		err = d.invoke(readCtx, sess, wireRequest{
			Operation:   "run",
			OperationID: opID,
			Config:      toWireConfig(cfg),
			Query:       &q,
			pool:        pool,
		}, &out, nil)
		return out, err
	})
}

func (d *Driver) Cancel(ctx context.Context, cfg model.Config, handle model.QueryHandle) error {
	if handle.Kind == model.MongoComment && strings.HasPrefix(handle.Text, workerHandlePrefix) && handle.ID != 0 {
		d.mu.Lock()
		sess := d.session
		d.mu.Unlock()
		if sess == nil || handle.Text != fmt.Sprintf("%s%d", workerHandlePrefix, sess.generation) {
			return core.Error{Kind: core.Conflict, Detail: "MongoDB query's worker session is no longer active"}
		}
		var stopped bool
		return d.invoke(ctx, sess, wireRequest{Operation: "query_cancel", OperationID: handle.ID}, &stopped, nil)
	}
	return d.Driver.Cancel(ctx, cfg, handle)
}

func (d *Driver) Close(ctx context.Context, key string) {
	d.closeSavedPool(ctx, d.takeSavedPool(key))
	d.Driver.Close(ctx, key)
}

type capturedSavedPool struct {
	reads []trackedRead
	pool  *savedReadPool
}

func (d *Driver) takeSavedPool(key string) capturedSavedPool {
	d.mu.Lock()
	defer d.mu.Unlock()
	captured := capturedSavedPool{pool: d.pools[key]}
	if captured.pool != nil {
		captured.pool.retired.Store(true)
		delete(d.pools, key)
	}
	for _, read := range d.reads {
		if read.key == key {
			captured.reads = append(captured.reads, read)
		}
	}
	return captured
}

func (d *Driver) closeSavedPool(ctx context.Context, captured capturedSavedPool) {
	// The already-issued invocation sends its cancellation on its own session.
	// Closing this scope must never start a worker or disrupt sibling reads.
	for _, read := range captured.reads {
		read.stop()
	}
	if pool := captured.pool; pool != nil {
		bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := d.retireSavedPool(bounded, pool); err != nil {
			reason := "worker"
			if errors.Is(err, context.DeadlineExceeded) {
				reason = "deadline"
			} else if errors.Is(err, context.Canceled) {
				reason = "canceled"
			}
			slog.Warn("installed MongoDB saved pool eviction was not confirmed", "reason", reason)
		}
		ctx = bounded
	}
	for _, read := range captured.reads {
		select {
		case <-read.done:
		case <-ctx.Done():
		}
	}
}

func (d *Driver) retireSavedPool(ctx context.Context, pool *savedReadPool) error {
	sess := pool.session
	select {
	case sess.poolCloseSlot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	// Only the single admitted control can own a blocked transport write.
	// The observer and later scopes retain their own cancellation deadlines.
	done := make(chan error, 1)
	go func() {
		defer func() { <-sess.poolCloseSlot }()
		done <- d.invoke(ctx, sess, wireRequest{Operation: "pool_close", pool: pool}, nil, nil)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Driver) SchemaNodeCounts(ctx context.Context, cfg model.Config, parent model.NodePath, labels []string) ([]model.SchemaCountEntry, error) {
	if counter, ok := d.Driver.(model.SchemaNodeCounter); ok {
		return counter.SchemaNodeCounts(ctx, cfg, parent, labels)
	}
	return []model.SchemaCountEntry{}, nil
}

func (d *Driver) Detach(key string) model.Driver {
	captured := d.takeSavedPool(key)
	detached := d.Driver.Detach(key)
	return &detachedDriver{Driver: detached, owner: d, captured: captured}
}

type detachedDriver struct {
	model.Driver
	owner    *Driver
	captured capturedSavedPool
}

func (d *detachedDriver) Cancel(ctx context.Context, cfg model.Config, handle model.QueryHandle) error {
	if handle.Kind == model.MongoComment && strings.HasPrefix(handle.Text, workerHandlePrefix) {
		for _, read := range d.captured.reads {
			if handle.Text == fmt.Sprintf("%s%d", workerHandlePrefix, read.session.generation) && read.id == handle.ID {
				var stopped bool
				return d.owner.invoke(ctx, read.session, wireRequest{Operation: "query_cancel", OperationID: handle.ID}, &stopped, nil)
			}
		}
		return core.Error{Kind: core.Conflict, Detail: "MongoDB query's worker session is no longer active"}
	}
	return d.Driver.Cancel(ctx, cfg, handle)
}

func (d *detachedDriver) Close(ctx context.Context, key string) {
	d.owner.closeSavedPool(ctx, d.captured)
	d.Driver.Close(ctx, key)
}

// Shutdown closes the installed MongoDB read worker stdin pipe and reaps the child.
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
