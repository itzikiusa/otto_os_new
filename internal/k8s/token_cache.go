package k8s

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/user"
	"otto/internal/chronotime"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const TokenRefreshMargin = 60 * time.Second
const TokenDefaultLifetime = 10 * time.Minute
const TokenMintTimeout = 30 * time.Second
const TokenRetryAfter = 120 * time.Second
const TokenNotApplicableFor = 6 * time.Hour

type TokenOptions struct {
	DataDir   string
	Executor  Executor
	LookupEnv func(string) (string, bool)
	Home      *string
}
type tokenEntry struct {
	path        *string
	freshUntil  time.Time
	fingerprint string
	refused     *string
}

func (e tokenEntry) outcome() (*string, error) {
	if e.refused != nil {
		return nil, core.Error{Kind: core.Invalid, Detail: *e.refused}
	}
	if e.path == nil {
		return nil, nil
	}
	path := *e.path
	return &path, nil
}

type TokenCache struct {
	mu        sync.Mutex
	entries   map[string]tokenEntry
	gates     map[string]chan struct{}
	dataDir   string
	executor  Executor
	lookup    func(string) (string, bool)
	home      *string
	now       func() time.Time
	ctx       context.Context
	cancel    context.CancelFunc
	work      sync.WaitGroup
	closed    bool
	closeOnce sync.Once
}

func NewTokenCache(o TokenOptions) (*TokenCache, error) {
	if o.DataDir == "" {
		return nil, fmt.Errorf("Kubernetes token cache requires owned data directory")
	}
	if o.Executor == nil {
		o.Executor = OSExecutor{}
	}
	lookup := o.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}
	home := o.Home
	if home == nil {
		if h, ok := lookup("HOME"); ok && h != "" {
			home = &h
		} else if o.LookupEnv == nil {
			if u, e := user.Current(); e == nil {
				home = &u.HomeDir
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &TokenCache{entries: map[string]tokenEntry{}, gates: map[string]chan struct{}{}, dataDir: o.DataDir, executor: o.Executor, lookup: lookup, home: home, now: time.Now, ctx: ctx, cancel: cancel}, nil
}
func (c *TokenCache) clock() time.Time { return c.now().Round(0) }
func (c *TokenCache) files(cluster Cluster) []string {
	if cluster.KubeconfigPath != nil {
		if p := strings.TrimSpace(*cluster.KubeconfigPath); p != "" {
			return []string{ExpandKubeconfigTilde(p, c.lookup)}
		}
	}
	if v, ok := c.lookup("KUBECONFIG"); ok && utf8.ValidString(v) && strings.TrimSpace(v) != "" {
		return strings.Split(v, string(os.PathListSeparator))
	}
	if c.home != nil {
		return []string{filepath.Join(*c.home, ".kube", "config")}
	}
	return nil
}
func modifiedNanos(path string) string {
	if info, e := os.Stat(path); e == nil && !info.ModTime().Before(time.Unix(0, 0)) {
		t := info.ModTime()
		value := strings.TrimLeft(fmt.Sprintf("%d%09d", t.Unix(), t.Nanosecond()), "0")
		if value != "" {
			return value
		}
	}
	return "0"
}
func (c *TokenCache) fingerprint(cluster Cluster) string {
	value := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	fp := value(cluster.KubeconfigPath) + "\x01" + cluster.ContextName + "\x01" + value(cluster.AWSAccountID)
	for _, p := range c.files(cluster) {
		fp += "\x02" + modifiedNanos(p)
	}
	return fp
}
func (c *TokenCache) freshEntry(cluster Cluster) (tokenEntry, bool) {
	fp := c.fingerprint(cluster)
	c.mu.Lock()
	entry, ok := c.entries[cluster.ID]
	closed := c.closed
	c.mu.Unlock()
	if closed || !ok || entry.fingerprint != fp || !c.clock().Before(entry.freshUntil) {
		return tokenEntry{}, false
	}
	if entry.path != nil {
		if info, e := os.Stat(*entry.path); e != nil || !info.Mode().IsRegular() {
			return tokenEntry{}, false
		}
	}
	return entry, true
}
func (c *TokenCache) Cached(cluster Cluster) *string {
	e, ok := c.freshEntry(cluster)
	if !ok || e.path == nil {
		return nil
	}
	path := *e.path
	return &path
}
func TokenDir(dataDir string) string { return filepath.Join(dataDir, "kube", "tokens") }
func TokenOverlayPath(dataDir, id string) string {
	safe := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, id)
	return filepath.Join(TokenDir(dataDir), "eks-"+safe+".json")
}
func (c *TokenCache) Forget(id string) {
	c.mu.Lock()
	delete(c.entries, id)
	delete(c.gates, id)
	c.mu.Unlock()
	if e := os.Remove(TokenOverlayPath(c.dataDir, id)); e != nil && !os.IsNotExist(e) {
		slog.Warn("k8s: could not remove exec token file", "error", e)
	}
}
func (c *TokenCache) OverlayFor(ctx context.Context, program string, cluster Cluster, env [][2]string) (*string, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, core.Error{Kind: core.Internal, Detail: "Kubernetes token cache closed"}
	}
	c.work.Add(1)
	c.mu.Unlock()
	defer c.work.Done()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	defer cancel()
	if e, ok := c.freshEntry(cluster); ok {
		return e.outcome()
	}
	c.mu.Lock()
	gate := c.gates[cluster.ID]
	if gate == nil {
		gate = make(chan struct{}, 1)
		c.gates[cluster.ID] = gate
	}
	c.mu.Unlock()
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if e, ok := c.freshEntry(cluster); ok {
		return e.outcome()
	}
	entry, mintErr := c.mint(ctx, program, cluster, env)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if mintErr != nil {
		hold := TokenRetryAfter
		var refused *string
		if mintErr.kind == mintNotApplicable || mintErr.kind == mintRefused {
			hold = TokenNotApplicableFor
		}
		if mintErr.kind == mintRefused {
			reason := mintErr.reason
			refused = &reason
			slog.Warn("k8s: credential plugin refused", "cluster", cluster.ID, "reason", reason)
		}
		if cluster.Source == EKS || mintErr.kind == mintFailed {
			slog.Debug("k8s: exec token cache skipped", "cluster", cluster.ID, "reason", mintErr.reason)
		}
		entry = tokenEntry{freshUntil: c.clock().Add(hold), fingerprint: c.fingerprint(cluster), refused: refused}
	}
	c.mu.Lock()
	if !c.closed {
		c.entries[cluster.ID] = entry
	}
	c.mu.Unlock()
	return entry.outcome()
}
func (c *TokenCache) Close() {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.cancel()
		c.mu.Unlock()
		c.work.Wait()
		c.mu.Lock()
		clear(c.entries)
		clear(c.gates)
		c.mu.Unlock()
	})
}

type mintFailureKind uint8

const (
	mintFailed mintFailureKind = iota
	mintNotApplicable
	mintRefused
)

type mintFailure struct {
	kind   mintFailureKind
	reason string
}

func mintError(kind mintFailureKind, reason string) *mintFailure {
	return &mintFailure{kind: kind, reason: reason}
}
func ExecInvocation(exec any) (string, []string, [][2]string, error) {
	command := stringAt(exec, "/command")
	if command == nil || strings.TrimSpace(*command) == "" {
		return "", nil, nil, fmt.Errorf("exec plugin has no command")
	}
	args := []string{}
	for _, v := range arrAt(exec, "/args") {
		if s, ok := v.(string); ok {
			args = append(args, s)
		}
	}
	env := [][2]string{}
	for _, v := range arrAt(exec, "/env") {
		name, value := stringAt(v, "/name"), stringAt(v, "/value")
		if name != nil && value != nil {
			env = append(env, [2]string{*name, *value})
		}
	}
	return *command, args, env, nil
}
func ParseExecCredential(stdout string) (string, *time.Time, error) {
	v, e := strictGatewayJSON([]byte(strings.TrimSpace(stdout)), "")
	if e != nil {
		return "", nil, fmt.Errorf("exec plugin output is not JSON")
	}
	token := stringAt(v, "/status/token")
	if token == nil || *token == "" {
		return "", nil, fmt.Errorf("exec credential has no token")
	}
	var expires *time.Time
	if raw := stringAt(v, "/status/expirationTimestamp"); raw != nil {
		if parsed, e := chronotime.ParseRFC3339(*raw); e == nil {
			// Pinned chrono0.4.45 datetime/mod.rs:1943 converts through Duration::new,
			// normalizing leap nanoseconds here; the shared lossless ToTime stays strict.
			value := time.Unix(parsed.Unix(), int64(parsed.Nanosecond())).UTC()
			expires = &value
		}
	}
	return *token, expires, nil
}
func (c *TokenCache) mint(ctx context.Context, program string, cluster Cluster, env [][2]string) (tokenEntry, *mintFailure) {
	fp := c.fingerprint(cluster)
	args := []string{}
	if cluster.KubeconfigPath != nil {
		if p := strings.TrimSpace(*cluster.KubeconfigPath); p != "" {
			args = append(args, "--kubeconfig", p)
		}
	}
	args = append(args, "config", "view", "--minify", "--flatten", "--raw", "-o", "json", "--context", cluster.ContextName)
	out, e := c.executor.Execute(ctx, Invocation{Program: program, Args: args, Env: env, Timeout: TokenMintTimeout})
	if e == nil && out.Status != 0 {
		e = ClassifyFailure(program, out.Stderr)
	}
	if e != nil {
		return tokenEntry{}, mintError(mintFailed, "config view: "+e.Error())
	}
	cfg, e := strictGatewayJSON([]byte(strings.TrimSpace(out.Stdout)), "")
	if e != nil {
		return tokenEntry{}, mintError(mintFailed, "config view: not JSON")
	}
	if e = CheckKubeconfig(cfg, nil); e != nil {
		return tokenEntry{}, mintError(mintRefused, e.Error())
	}
	exec, ok := valueAt(cfg, "/users/0/user/exec")
	if !ok {
		return tokenEntry{}, mintError(mintNotApplicable, "user has no exec plugin")
	}
	if boolAt(exec, "/provideClusterInfo") {
		return tokenEntry{}, mintError(mintNotApplicable, "exec plugin wants cluster info")
	}
	plugin, pluginArgs, pluginEnv, e := ExecInvocation(exec)
	if e != nil {
		return tokenEntry{}, mintError(mintFailed, e.Error())
	}
	pluginEnv = append(append([][2]string{}, env...), pluginEnv...)
	api := strDefault(exec, "/apiVersion", "client.authentication.k8s.io/v1beta1")
	pluginEnv = append(pluginEnv, [2]string{"KUBERNETES_EXEC_INFO", actionJSON(map[string]any{"apiVersion": api, "kind": "ExecCredential", "spec": map[string]any{"interactive": false}})})
	cred, e := c.executor.Execute(ctx, Invocation{Program: plugin, Args: pluginArgs, Env: pluginEnv, Timeout: TokenMintTimeout})
	if e != nil {
		return tokenEntry{}, mintError(mintFailed, "exec plugin could not run")
	}
	if cred.Status != 0 {
		return tokenEntry{}, mintError(mintFailed, fmt.Sprintf("exec plugin exited %d", cred.Status))
	}
	token, expires, e := ParseExecCredential(cred.Stdout)
	if e != nil {
		kind := mintFailed
		if strings.Contains(e.Error(), "has no token") {
			kind = mintNotApplicable
		}
		return tokenEntry{}, mintError(kind, e.Error())
	}
	for _, u := range arrAt(cfg, "/users") {
		if obj, ok := valueAt(u, "/user"); ok {
			if userMap, ok := obj.(map[string]any); ok {
				clear(userMap)
				userMap["token"] = token
			}
		}
	}
	path := TokenOverlayPath(c.dataDir, cluster.ID)
	if e = writeTokenPrivate(path, []byte(actionJSON(cfg))); e != nil {
		return tokenEntry{}, mintError(mintFailed, "write token file: "+e.Error())
	}
	now := c.clock()
	if expires == nil {
		value := now.Add(TokenDefaultLifetime)
		expires = &value
	}
	freshUntil := expires.Add(-TokenRefreshMargin)
	if !freshUntil.After(now) {
		return tokenEntry{}, mintError(mintFailed, "token already expiring")
	}
	return tokenEntry{path: &path, freshUntil: freshUntil, fingerprint: fp}, nil
}
func writeTokenPrivate(path string, body []byte) error {
	dir := filepath.Dir(path)
	if e := os.MkdirAll(dir, 0777); e != nil {
		return e
	}
	if e := os.Chmod(dir, 0700); e != nil {
		return e
	}
	tmp := strings.TrimSuffix(path, filepath.Ext(path)) + ".json.tmp"
	_ = os.Remove(tmp)
	f, e := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	if _, e = f.Write(body); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	return os.Rename(tmp, path)
}
