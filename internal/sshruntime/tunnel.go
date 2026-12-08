// Package sshruntime owns actual system-ssh forwarding children. Readiness
// requires the child's own bind proof, never an unrelated listener alone.
package sshruntime

import (
	"context"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"otto/internal/core"
	"otto/internal/sshplan"
)

type Options struct {
	Starter                                  Starter
	Reserve                                  func() (uint16, error)
	Dial                                     func(context.Context, uint16) error
	ReadyTimeout, PollInterval, DrainTimeout time.Duration
}
type Tunnel struct {
	process  Process
	port     uint16
	tap      *stderrTap
	done     chan struct{}
	once     sync.Once
	closeErr error
}

func (t *Tunnel) LocalHost() string { return "127.0.0.1" }
func (t *Tunnel) LocalPort() uint16 { return t.port }
func (t *Tunnel) IsAlive() bool {
	select {
	case <-t.done:
		return false
	default:
		return true
	}
}
func (t *Tunnel) LastStderr() *string {
	t.tap.mu.Lock()
	defer t.tap.mu.Unlock()
	if t.tap.last == "" {
		return nil
	}
	s := t.tap.last
	return &s
}
func (t *Tunnel) Close() error {
	t.once.Do(func() { t.closeErr = t.process.Kill(); <-t.done })
	return t.closeErr
}
func Open(ctx context.Context, c sshplan.TunnelConfig, remoteHost string, remotePort uint16, o Options) (*Tunnel, error) {
	if e := c.Validate(); e != nil {
		return nil, e
	}
	return launch(ctx, func(port uint16) ([]string, error) { return sshplan.LocalForwardArgs(c, port, remoteHost, remotePort) }, o)
}
func OpenSOCKS(ctx context.Context, c sshplan.TunnelConfig, o Options) (*Tunnel, error) {
	if e := c.Validate(); e != nil {
		return nil, e
	}
	return launch(ctx, func(port uint16) ([]string, error) { return sshplan.SOCKSForwardArgs(c, port) }, o)
}
func normalized(o Options) Options {
	if o.Reserve == nil {
		o.Reserve = reserve
	}
	if o.Dial == nil {
		o.Dial = dial
	}
	if o.ReadyTimeout <= 0 {
		o.ReadyTimeout = 12 * time.Second
	}
	if o.PollInterval <= 0 {
		o.PollInterval = 150 * time.Millisecond
	}
	if o.DrainTimeout <= 0 {
		o.DrainTimeout = 2 * time.Second
	}
	if o.Starter == nil {
		o.Starter = OSStarter{DrainTimeout: o.DrainTimeout}
	}
	return o
}
func launch(ctx context.Context, args func(uint16) ([]string, error), o Options) (*Tunnel, error) {
	o = normalized(o)
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		port, e := o.Reserve()
		if e != nil {
			return nil, e
		}
		argv, e := args(port)
		if e != nil {
			return nil, e
		}
		t, e := launchOnce(ctx, port, argv, o)
		if e == nil {
			return t, nil
		}
		last = e
		lower := strings.ToLower(e.Error())
		if !strings.Contains(lower, "bind") && !strings.Contains(lower, "address already in use") {
			break
		}
	}
	return nil, last
}
func launchOnce(ctx context.Context, port uint16, args []string, o Options) (*Tunnel, error) {
	tap := &stderrTap{port: port}
	process, e := o.Starter.Start(ctx, sshplan.CommandSpec{Program: "ssh", Args: args}, tap)
	if e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "failed to start ssh tunnel: " + e.Error()}
	}
	t := &Tunnel{process: process, port: port, tap: tap, done: make(chan struct{})}
	var waitErr error
	go func() { waitErr = process.Wait(); tap.finish(); close(t.done) }()
	deadline := time.NewTimer(o.ReadyTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(o.PollInterval)
	defer ticker.Stop()
	for {
		if e := ctx.Err(); e != nil {
			_ = t.Close()
			return nil, e
		}
		select {
		case <-t.done:
			return nil, t.failure(exitFallback(waitErr))
		default:
		}
		if tap.ready() {
			dialCtx, cancel := context.WithTimeout(ctx, o.PollInterval)
			e := o.Dial(dialCtx, port)
			cancel()
			if e == nil {
				if t.IsAlive() {
					return t, nil
				}
				return nil, t.failure(exitFallback(waitErr))
			}
		}
		select {
		case <-ctx.Done():
			_ = t.Close()
			return nil, ctx.Err()
		case <-t.done:
			return nil, t.failure(exitFallback(waitErr))
		case <-deadline.C:
			_ = t.Close()
			return nil, t.failure("did not become ready within 12s")
		case <-ticker.C:
		}
	}
}
func exitFallback(e error) string {
	if e == nil {
		return "exited early (exit status: 0)"
	}
	return "exited early (" + e.Error() + ")"
}
func (t *Tunnel) failure(fallback string) error {
	t.tap.mu.Lock()
	text := t.tap.text
	t.tap.mu.Unlock()
	line, hint := sshplan.DiagnoseSSH(text)
	if line == "" {
		return core.Error{Kind: core.Upstream, Detail: "ssh tunnel " + fallback}
	}
	if hint != nil {
		line += " — " + *hint
	}
	return core.Error{Kind: core.Upstream, Detail: "ssh tunnel failed: " + line}
}
func reserve() (uint16, error) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return 0, core.Error{Kind: core.Internal, Detail: "reserve local port: " + e.Error()}
	}
	port := l.Addr().(*net.TCPAddr).Port
	e = l.Close()
	if e != nil {
		return 0, e
	}
	return uint16(port), nil
}
func dial(ctx context.Context, port uint16) error {
	c, e := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))))
	if e == nil {
		e = c.Close()
	}
	return e
}

const stderrKeep = 16 * 1024

type stderrTap struct {
	mu         sync.Mutex
	port       uint16
	proof      bool
	text, last string
	partial    []byte
}

// Write drains for the child's full lifetime. Partial lines are bounded too,
// preventing a hostile or broken child from growing a never-ending line.
func (t *stderrTap) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, b := range p {
		if b == '\n' {
			t.line(string(t.partial))
			t.partial = t.partial[:0]
		} else if len(t.partial) < stderrKeep {
			t.partial = append(t.partial, b)
		}
	}
	return len(p), nil
}
func (t *stderrTap) line(raw string) {
	line := strings.TrimSpace(raw)
	if line == "" {
		return
	}
	if sshplan.IsForwardReadyLine(line, t.port) {
		t.proof = true
	}
	if strings.HasPrefix(line, "debug") {
		return
	}
	if len(t.text) < stderrKeep {
		available := stderrKeep - len(t.text)
		appendix := line + "\n"
		if len(appendix) > available {
			appendix = appendix[:available]
		}
		t.text += appendix
	}
	t.last = line
}
func (t *stderrTap) finish() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.partial) > 0 {
		t.line(string(t.partial))
		t.partial = t.partial[:0]
	}
}
func (t *stderrTap) ready() bool { t.mu.Lock(); defer t.mu.Unlock(); return t.proof }
