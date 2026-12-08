package k8s

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/textproto"
	"os"
	"otto/internal/core"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const ProxyReadyTimeout = 10 * time.Second
const ProxyMaxIdle = 32
const proxyAcceptPods = `^/api/v1/namespaces/[^/]+/pods/[^/]+/proxy(/.*)?$`
const proxyAcceptRead = `^/api/v1/namespaces/[^/]+/pods/[^/]+/proxy(/.*)?$,^/api/v1/namespaces/[^/]+/events$,^/apis/metrics\.k8s\.io/v1beta1/namespaces/[^/]+/pods$`
const proxyAcceptLists = `^/api/v1/(namespaces/[^/]+/)?(pods|services|configmaps|secrets|persistentvolumeclaims|events)$,^/apis/(apps/v1/(namespaces/[^/]+/)?(deployments|statefulsets|daemonsets|replicasets)|batch/v1/(namespaces/[^/]+/)?(jobs|cronjobs)|networking\.k8s\.io/v1/(namespaces/[^/]+/)?ingresses|autoscaling/v2/(namespaces/[^/]+/)?horizontalpodautoscalers|argoproj\.io/v1alpha1/(namespaces/[^/]+/)?(rollouts|applications)|metrics\.k8s\.io/v1beta1/(namespaces/[^/]+/)?pods)$`
const proxyRejectRead = "POST,PUT,PATCH,DELETE,CONNECT,OPTIONS,TRACE"
const proxyRejectMutating = "CONNECT,OPTIONS,TRACE"

type ProxyMode uint8

const (
	ProxyMonitor ProxyMode = iota
	ProxyMutating
	ProxyLists
)

type ProxyOptions struct {
	TempDir     string
	Environment []string
	LookupEnv   func(string) (string, bool)
	Home        *string
}

// KubeProxy owns one actual kubectl process, private Unix socket and bounded
// HTTP/1.1 keep-alive pool. Its credential fingerprint stays in memory only.
type KubeProxy struct {
	process                *logProcess
	dir, sock, fingerprint string
	lookup                 func(string) (string, bool)
	home                   *string
	transport              *unixHTTPClient
	stdoutDone             chan struct{}
	closeOnce              sync.Once
}

func KubeconfigFiles(k *Kubectl, lookup func(string) (string, bool), home *string) []string {
	for i, a := range k.BaseStream {
		if a == "--kubeconfig" && i+1 < len(k.BaseStream) {
			return []string{k.BaseStream[i+1]}
		}
	}
	value, found := "", false
	for _, e := range k.Env {
		if e[0] == "KUBECONFIG" {
			value, found = e[1], true
			break
		}
	}
	if !found && lookup != nil {
		value, found = lookup("KUBECONFIG")
	}
	if found && strings.TrimSpace(value) != "" {
		return filepath.SplitList(value)
	}
	if home != nil {
		return []string{filepath.Join(*home, ".kube", "config")}
	}
	return nil
}
func proxyFingerprint(k *Kubectl, lookup func(string) (string, bool), home *string) string {
	var s strings.Builder
	s.WriteString(k.Program)
	for _, a := range k.BaseStream {
		s.WriteByte(1)
		s.WriteString(a)
	}
	for _, e := range k.Env {
		s.WriteByte(2)
		s.WriteString(e[0])
		s.WriteByte('=')
		s.WriteString(e[1])
	}
	for _, p := range KubeconfigFiles(k, lookup, home) {
		ns := "0"
		if info, e := os.Stat(p); e == nil && !info.ModTime().Before(time.Unix(0, 0)) {
			t := info.ModTime()
			ns = strconv.FormatInt(t.Unix(), 10) + fmt.Sprintf("%09d", t.Nanosecond())
			ns = strings.TrimLeft(ns, "0")
			if ns == "" {
				ns = "0"
			}
		}
		s.WriteByte(3)
		s.WriteString(p)
		s.WriteByte('@')
		s.WriteString(ns)
	}
	return s.String()
}
func proxyEnvironment(o ProxyOptions) (func(string) (string, bool), *string) {
	lookup := o.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
		if o.Environment != nil {
			env := map[string]string{}
			for _, entry := range o.Environment {
				if k, v, ok := strings.Cut(entry, "="); ok {
					env[k] = v
				}
			}
			lookup = func(k string) (string, bool) { v, ok := env[k]; return v, ok }
		}
	}
	home := o.Home
	if home == nil {
		if h, ok := lookup("HOME"); ok && h != "" {
			home = &h
		} else if o.Environment == nil && o.LookupEnv == nil {
			if h, e := os.UserHomeDir(); e == nil {
				home = &h
			}
		}
	}
	return lookup, home
}

type proxyReason struct {
	mu             sync.Mutex
	partial, first string
	discard        bool
}

func (r *proxyReason) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.discard || r.first != "" {
		return len(p), nil
	}
	r.partial += string(p)
	for {
		line, rest, ok := strings.Cut(r.partial, "\n")
		if !ok {
			break
		}
		r.partial = rest
		if line = strings.TrimSpace(lossyUTF8([]byte(line))); line != "" {
			r.first = line
			r.partial = ""
			break
		}
	}
	return len(p), nil
}
func (r *proxyReason) reason(eof bool) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.first != "" {
		return r.first
	}
	if eof {
		return strings.TrimSpace(lossyUTF8([]byte(r.partial)))
	}
	return ""
}
func (r *proxyReason) drop() {
	r.mu.Lock()
	r.discard = true
	r.partial = ""
	r.first = ""
	r.mu.Unlock()
}

func StartProxy(ctx context.Context, k *Kubectl, mode ProxyMode, o ProxyOptions) (*KubeProxy, error) {
	dir, e := os.MkdirTemp(o.TempDir, "ok8s-")
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "kubectl proxy dir: " + e.Error()}
	}
	sock := filepath.Join(dir, "s")
	accept, reject := proxyAcceptRead, proxyRejectRead
	switch mode {
	case ProxyMutating:
		accept, reject = proxyAcceptPods, proxyRejectMutating
	case ProxyLists:
		accept = proxyAcceptLists
	}
	reason := &proxyReason{}
	p, e := (LogRunner{Environment: o.Environment}).spawnWithStderr(context.Background(), Invocation{Program: k.Program, Args: k.ArgvStream("proxy", "--unix-socket="+sock, "--accept-paths="+accept, "--reject-methods="+reject), Env: k.Env}, reason)
	if e != nil {
		_ = os.RemoveAll(dir)
		return nil, e
	}
	lookup, home := proxyEnvironment(o)
	gw := &KubeProxy{process: p, dir: dir, sock: sock, fingerprint: proxyFingerprint(k, lookup, home), lookup: lookup, home: home, stdoutDone: make(chan struct{})}
	gw.transport = newUnixHTTPClient(sock)
	ready := make(chan bool, 1)
	go func() {
		defer close(gw.stdoutDone)
		reported := false
		reader := bufio.NewReader(p.stdout)
		for {
			line, e := reader.ReadString('\n')
			if !reported && strings.HasPrefix(line, "Starting to serve on") {
				ready <- true
				reported = true
			}
			if e != nil {
				if !reported {
					ready <- false
				}
				return
			}
		}
	}()
	timer := time.NewTimer(ProxyReadyTimeout)
	defer timer.Stop()
	timedOut := false
	select {
	case ok := <-ready:
		if ok {
			reason.drop()
			return gw, nil
		}
	case <-timer.C:
		timedOut = true
	case <-ctx.Done():
		gw.Close()
		return nil, ctx.Err()
	}
	wait := time.NewTimer(500 * time.Millisecond)
	eof := false
	select {
	case <-p.errDone:
		eof = true
	case <-wait.C:
	case <-ctx.Done():
	}
	wait.Stop()
	detail := reason.reason(eof)
	gw.Close()
	if timedOut {
		return nil, core.Error{Kind: core.Upstream, Detail: "kubectl proxy did not become ready within 10s"}
	}
	return nil, core.Error{Kind: core.Upstream, Detail: "kubectl proxy exited: " + Redact(detail)}
}
func (g *KubeProxy) UsableFor(k *Kubectl) bool {
	select {
	case <-g.process.done:
		return false
	case <-g.process.ctx.Done():
		return false
	default:
		return g.fingerprint == proxyFingerprint(k, g.lookup, g.home)
	}
}
func (g *KubeProxy) Close() error {
	g.closeOnce.Do(func() { g.process.close(); g.transport.CloseIdleConnections(); <-g.stdoutDone; _ = os.RemoveAll(g.dir) })
	return nil
}
func (g *KubeProxy) Request(ctx context.Context, method, path string, headers [][2]string, body []byte, timeout time.Duration, cap int) (RawResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stop := context.AfterFunc(g.process.ctx, cancel)
	defer stop()
	resp, e := g.transport.roundTrip(ctx, func() (*http.Request, error) {
		target, e := proxyRequestTarget(path)
		if e != nil {
			return nil, e
		}
		req, e := http.NewRequestWithContext(ctx, method, "http://localhost", bytes.NewReader(body))
		if e != nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "proxy request: " + e.Error()}
		}
		// Opaque preserves the source http::Uri request target: its valid UTF-8,
		// quotes/braces and literal percent bytes are not URL-normalized by Go.
		req.URL.Opaque = target
		req.Host = "localhost"
		req.Header["User-Agent"] = []string{""}
		for _, h := range headers {
			if strings.EqualFold(h[0], "host") {
				continue
			}
			if !validProxyHeader(h[0], h[1]) {
				return nil, core.Error{Kind: core.Invalid, Detail: "proxy request: invalid HTTP header"}
			}
			req.Header.Add(h[0], h[1])
		}
		return req, nil
	})
	if e != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return RawResponse{}, core.Error{Kind: core.Upstream, Detail: "timeout"}
		}
		var d core.Error
		if errors.As(e, &d) {
			return RawResponse{}, d
		}
		return RawResponse{}, core.Error{Kind: core.Upstream, Detail: "kubectl proxy: " + e.Error()}
	}
	defer resp.Body.Close()
	if cap < 0 {
		cap = 0
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, int64(cap)+1))
	if e != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return RawResponse{}, core.Error{Kind: core.Upstream, Detail: "timeout"}
		}
		return RawResponse{}, core.Error{Kind: core.Upstream, Detail: "read body: " + e.Error()}
	}
	truncated := len(raw) > cap
	if truncated {
		raw = raw[:cap]
	}
	keys := make([]string, 0, len(resp.Header))
	for key := range resp.Header {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	pairs := [][2]string{}
	for _, key := range keys {
		for _, v := range resp.Header[key] {
			pairs = append(pairs, [2]string{strings.ToLower(key), lossyUTF8([]byte(v))})
		}
	}
	return RawResponse{Status: resp.StatusCode, Headers: pairs, Body: raw, Truncated: truncated}, nil
}
func validProxyHeader(name, value string) bool {
	if name == "" {
		return false
	}
	for _, c := range []byte(name) {
		if !strings.ContainsRune("!#$%&'*+-.^_`|~0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", rune(c)) {
			return false
		}
	}
	if textproto.TrimString(name) != name {
		return false
	}
	for _, c := range []byte(value) {
		if c == 127 || c < 32 && c != '\t' {
			return false
		}
	}
	return true
}

// Gateway callers pass origin-form paths. Match pinned http::Uri's path/query
// byte classes rather than net/url's percent decoder and escaping policy.
func proxyRequestTarget(path string) (string, error) {
	bad := func() (string, error) {
		return "", core.Error{Kind: core.Invalid, Detail: "proxy request: invalid URI"}
	}
	if len(path) == 0 || len(path) > 65534 || !utf8.ValidString(path) {
		return bad()
	}
	if path == "*" {
		return path, nil
	}
	if path[0] != '/' {
		return bad()
	}
	query := false
	for i, b := range []byte(path) {
		if b == '#' {
			return path[:i], nil
		}
		if b == '?' {
			query = true
			continue
		}
		valid := b >= 128 || b == 0x21 || b >= 0x24 && b <= 0x3b || b == 0x3d
		if query {
			valid = valid || b >= 0x3f && b <= 0x7e
		} else {
			valid = valid || b >= 0x40 && b <= 0x5f || b >= 0x61 && b <= 0x7a || b == 0x7c || b == 0x7e || b == '"' || b == '{' || b == '}'
		}
		if !valid {
			return bad()
		}
	}
	return path, nil
}
