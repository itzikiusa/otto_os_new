package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"strings"
	"sync"
)

type Config struct {
	dbconfig.ResolvedConfig
	Lifecycle *Lifecycle
}

func FromConfig(c dbconfig.ResolvedConfig) Config { return Config{ResolvedConfig: c} }
func (c Config) String() string                   { return c.ResolvedConfig.String() }
func (c Config) GoString() string                 { return c.String() }
func (c Config) MarshalJSON() ([]byte, error) {
	return nil, errors.New("resolved database credentials are not serializable")
}
func (c Config) Check() error { return c.Lifecycle.Check() }
func (c Config) Context(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	if c.Lifecycle == nil {
		return ctx, cancel
	}
	c.Lifecycle.init()
	stop := context.AfterFunc(c.Lifecycle.ctx, cancel)
	return ctx, func() { stop(); cancel() }
}
func (c Config) CacheKey() string {
	p := map[string]json.RawMessage{}
	for k, v := range c.Params {
		switch k {
		case "__read_only_execution", "__mysql_local_infile_authorized", "__mongosh_authorized", "__access_scope":
			// Per-operation authority does not change the native session.
			// The pool owner remains part of the session identity.
			continue
		}
		p[k] = v
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(p) != nil {
		buf.Reset()
	}
	params := strings.TrimSuffix(buf.String(), "\n")
	mode := "Disabled"
	if c.TLS.Mode == dbconfig.Preferred {
		mode = "Preferred"
	} else if c.TLS.Mode == dbconfig.Required {
		mode = "Required"
	}
	lenPW := 0
	if c.Password != nil {
		lenPW = len(*c.Password)
	}
	raw := fmt.Sprintf("%s|%s|%d|%s|pw%d|%s|%s|%t|%s|%s|%s|%s|%s", c.Engine, c.Host, c.Port, str(c.User), lenPW, str(c.Database), mode, c.TLS.Verify, str(c.TLS.CACert), str(c.TLS.ClientCert), str(c.TLS.ClientKey), str(c.TLS.ServerName), params)
	sum := sha256.Sum256([]byte(raw))
	return string(c.Engine) + "|" + hex.EncodeToString(sum[:])
}
func str(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

type Lifecycle struct {
	once   sync.Once
	ctx    context.Context
	cancel context.CancelFunc
}

func NewLifecycle() *Lifecycle { l := &Lifecycle{}; l.init(); return l }
func (l *Lifecycle) init() {
	if l != nil {
		l.once.Do(func() { l.ctx, l.cancel = context.WithCancel(context.Background()) })
	}
}
func (l *Lifecycle) Retire() {
	if l == nil {
		return
	}
	l.init()
	l.cancel()
}
func (l *Lifecycle) Check() error {
	if l == nil {
		return nil
	}
	l.init()
	select {
	case <-l.ctx.Done():
		return core.Error{Kind: core.Conflict, Detail: "Connection closed; retry to reconnect"}
	default:
		return nil
	}
}
func (l *Lifecycle) Done() <-chan struct{} {
	if l == nil {
		return nil
	}
	l.init()
	return l.ctx.Done()
}
func RunWithLifecycle[T any](ctx context.Context, c Config, work func(context.Context) (T, error)) (T, error) {
	var zero T
	if e := c.Check(); e != nil {
		return zero, e
	}
	run, cancel := c.Context(ctx)
	defer cancel()
	v, e := work(run)
	if stopped := c.Check(); stopped != nil {
		return zero, stopped
	}
	return v, e
}

type HandleKind uint8

const (
	MysqlConnID HandleKind = iota
	PostgresBackendPID
	ClickhouseQueryID
	MongoComment
)

type QueryHandle struct {
	Kind HandleKind
	ID   uint64
	PID  int32
	Text string
}
type CancelToken struct {
	mu      sync.Mutex
	handle  *QueryHandle
	retired bool
	stopped bool
	users   sync.WaitGroup
}

func (t *CancelToken) Set(h QueryHandle) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.retired {
		t.handle = &h
	}
}
func (t *CancelToken) Handle() *QueryHandle {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.handle == nil {
		return nil
	}
	h := *t.handle
	return &h
}

// PinHandle keeps this execution's native checkout from returning to its pool
// until the caller has released the cancellation lease.
func (t *CancelToken) PinHandle() (*QueryHandle, func()) {
	return t.pinHandle(false)
}

// StopAndPinHandle ends statement admission while retaining the native checkout
// for the out-of-band cancellation command.
func (t *CancelToken) StopAndPinHandle() (*QueryHandle, func()) {
	return t.pinHandle(true)
}

func (t *CancelToken) pinHandle(stop bool) (*QueryHandle, func()) {
	if t == nil {
		return nil, func() {}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopped = t.stopped || stop
	if t.retired || t.handle == nil {
		return nil, func() {}
	}
	h := *t.handle
	t.users.Add(1)
	return &h, t.users.Done
}

// AdmitStatement orders the next statement against cancellation without
// holding the token lock while talking to the database.
func (t *CancelToken) AdmitStatement() bool {
	if t == nil {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.stopped
}

// RetireHandle prevents a late cancellation from targeting a reused checkout.
// The owning driver calls it before the checkout is returned to its pool.
func (t *CancelToken) RetireHandle() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.retired = true
	t.mu.Unlock()
	t.users.Wait()
}
