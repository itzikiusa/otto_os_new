package model

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/dbconfig"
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
		if k != "__read_only_execution" && k != "__mysql_local_infile_authorized" {
			p[k] = v
		}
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
	raw := fmt.Sprintf("%s|%s|%d|%s|%s|%s|%s|%t|%s|%s|%s|%s|%s", c.Engine, c.Host, c.Port, str(c.User), passwordDigest(c.Password), str(c.Database), mode, c.TLS.Verify, str(c.TLS.CACert), str(c.TLS.ClientCert), str(c.TLS.ClientKey), str(c.TLS.ServerName), params)
	mac := hmac.New(sha256.New, cacheKeySecret())
	_, _ = mac.Write([]byte(raw))
	return string(c.Engine) + "|" + hex.EncodeToString(mac.Sum(nil))
}

var (
	cacheKeySecretOnce sync.Once
	cacheKeySecretKey  [32]byte
)

func cacheKeySecret() []byte {
	cacheKeySecretOnce.Do(func() {
		_, _ = rand.Read(cacheKeySecretKey[:])
	})
	return cacheKeySecretKey[:]
}
func passwordDigest(pw *string) string {
	if pw == nil {
		return "pw:none"
	}
	mac := hmac.New(sha256.New, cacheKeySecret())
	_, _ = mac.Write([]byte(*pw))
	return fmt.Sprintf("pw:%d:%x", len(*pw), mac.Sum(nil))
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
	mu     sync.Mutex
	handle *QueryHandle
}

func (t *CancelToken) Set(h QueryHandle) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.handle = &h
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
