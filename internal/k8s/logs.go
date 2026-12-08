package k8s

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"otto/internal/awsenv"
	"otto/internal/core"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const LogsTimeout = 60 * time.Second
const LogsCap = 5 * 1024 * 1024
const MaxLogRequests = 100
const MaxTail int64 = 100000
const StderrRing = 8 * 1024

type LogsQuery struct {
	Container  *string `json:"container"`
	Tail       *int64  `json:"tail"`
	Since      *string `json:"since"`
	Previous   *bool   `json:"previous"`
	Follow     *bool   `json:"follow"`
	Timestamps *bool   `json:"timestamps"`
}
type SelectorLogsQuery struct {
	NS       string `json:"ns"`
	Selector string `json:"selector"`
	LogsQuery
}
type LogTarget struct {
	value    string
	selector bool
}

func PodLogTarget(pod string) LogTarget           { return LogTarget{value: pod} }
func SelectorLogTarget(selector string) LogTarget { return LogTarget{value: selector, selector: true} }
func ValidateLogTarget(ns string, target LogTarget, q LogsQuery) error {
	if e := ValidateName("namespace", ns); e != nil {
		return e
	}
	if target.selector {
		if strings.TrimSpace(target.value) == "" {
			return core.Error{Kind: core.Invalid, Detail: "selector is required"}
		}
	} else if e := ValidateName("pod", target.value); e != nil {
		return e
	}
	if q.Container != nil && strings.TrimSpace(*q.Container) != "" {
		return ValidateName("container", strings.TrimSpace(*q.Container))
	}
	return nil
}
func LogsArgs(ns, pod string, q LogsQuery) []string { return LogTargetArgs(ns, PodLogTarget(pod), q) }
func LogTargetArgs(ns string, target LogTarget, q LogsQuery) []string {
	a := []string{"logs"}
	container := ""
	if q.Container != nil {
		container = strings.TrimSpace(*q.Container)
	}
	if target.selector {
		a = append(a, "--selector="+target.value, "--prefix", "--max-log-requests=100")
		if container == "" {
			a = append(a, "--all-containers")
		}
	}
	a = append(a, "--namespace="+ns)
	if container != "" {
		a = append(a, "--container="+container)
	}
	tail := int64(500)
	if q.Tail != nil {
		tail = *q.Tail
	}
	if tail > MaxTail {
		tail = MaxTail
	}
	if tail >= 0 {
		a = append(a, "--tail="+strconv.FormatInt(tail, 10))
	}
	if q.Since != nil {
		if s := strings.TrimSpace(*q.Since); s != "" {
			flag := "--since="
			if strings.Contains(s, "T") && strings.Contains(s, ":") {
				flag = "--since-time="
			}
			a = append(a, flag+s)
		}
	}
	if q.Previous != nil && *q.Previous {
		a = append(a, "--previous")
	}
	if q.Timestamps != nil && *q.Timestamps {
		a = append(a, "--timestamps")
	}
	if q.Follow != nil && *q.Follow {
		a = append(a, "-f")
	} else {
		a = append(a, "--limit-bytes=5242880")
	}
	if !target.selector {
		a = append(a, "--", target.value)
	}
	return a
}
func CapLogTail(text string, cap int) string {
	if len(text) <= cap {
		return text
	}
	if cap < 0 {
		cap = 0
	}
	start := len(text) - cap
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	cut := start
	if i := strings.IndexByte(text[start:], '\n'); i >= 0 {
		cut += i + 1
	}
	return fmt.Sprintf("[otto: output truncated to the last %d bytes]\n%s", cap, text[cut:])
}

// LogRunner executes the source logs commands directly, without command retry
// or a default/current cluster. Environment is injectable for private fixtures;
// nil inherits the daemon environment with only AWS_PROFILE removed.
type LogRunner struct{ Environment []string }

func (r LogRunner) Fetch(ctx context.Context, k *Kubectl, ns string, target LogTarget, q LogsQuery) (string, error) {
	if e := ValidateLogTarget(ns, target, q); e != nil {
		return "", e
	}
	no := false
	q.Follow = &no
	status, text, stderr, e := r.readCapped(ctx, Invocation{Program: k.Program, Args: k.Argv(LogTargetArgs(ns, target, q)...), Env: k.Env}, LogsCap, LogsTimeout)
	if e != nil {
		return "", e
	}
	if status != 0 {
		return "", ClassifyFailure(k.Program, stderr)
	}
	return text, nil
}
func (r LogRunner) Follow(ctx context.Context, k *Kubectl, ns string, target LogTarget, q LogsQuery) (io.ReadCloser, error) {
	if e := ValidateLogTarget(ns, target, q); e != nil {
		return nil, e
	}
	yes := true
	q.Follow = &yes
	return r.follow(ctx, Invocation{Program: k.Program, Args: k.ArgvStream(LogTargetArgs(ns, target, q)...), Env: k.Env})
}

type tailRing struct {
	mu        sync.Mutex
	bytes     []byte
	cap       int
	truncated bool
}

func (r *tailRing) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := len(p)
	if len(r.bytes)+n > r.cap {
		r.truncated = true
	}
	if n >= r.cap {
		r.bytes = append(r.bytes[:0], p[n-r.cap:]...)
	} else {
		excess := len(r.bytes) + n - r.cap
		if excess > 0 {
			copy(r.bytes, r.bytes[excess:])
			r.bytes = r.bytes[:len(r.bytes)-excess]
		}
		r.bytes = append(r.bytes, p...)
	}
	return n, nil
}
func (r *tailRing) snapshot() ([]byte, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]byte(nil), r.bytes...), r.truncated
}

type logProcess struct {
	cmd        *exec.Cmd
	stdout     *os.File
	stderrPipe *os.File
	stderr     *tailRing
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	errDone    chan struct{}
	stopClose  func() bool
	waitErr    error
	closeOnce  sync.Once
}

func (r LogRunner) spawn(ctx context.Context, inv Invocation) (*logProcess, error) {
	return r.spawnWithStderr(ctx, inv, nil)
}
func (r LogRunner) spawnWithStderr(ctx context.Context, inv Invocation, stderrSink io.Writer) (*logProcess, error) {
	return r.spawnWithStderrMapped(ctx, inv, stderrSink, func(err error) error { return SpawnError(inv.Program, err) })
}
func (r LogRunner) spawnWithStderrMapped(ctx context.Context, inv Invocation, stderrSink io.Writer, spawnError func(error) error) (*logProcess, error) {
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, inv.Program, inv.Args...)
	cmd.WaitDelay = 2 * time.Second
	environment := r.Environment
	if environment == nil {
		environment = os.Environ()
	}
	cmd.Env = awsenv.ApplyInherited(environment, inv.Env)
	out, w, e := os.Pipe()
	if e != nil {
		cancel()
		return nil, core.Error{Kind: core.Internal, Detail: inv.Program + ": " + e.Error()}
	}
	errPipe, errWriter, e := os.Pipe()
	if e != nil {
		cancel()
		_ = out.Close()
		_ = w.Close()
		return nil, core.Error{Kind: core.Internal, Detail: inv.Program + ": " + e.Error()}
	}
	p := &logProcess{cmd: cmd, stdout: out, stderrPipe: errPipe, stderr: &tailRing{cap: StderrRing}, ctx: ctx, cancel: cancel, done: make(chan struct{}), errDone: make(chan struct{})}
	cmd.Stdout = w
	cmd.Stderr = errWriter
	e = cmd.Start()
	_ = w.Close()
	_ = errWriter.Close()
	if e != nil {
		cancel()
		_ = out.Close()
		_ = errPipe.Close()
		return nil, spawnError(e)
	}
	p.stopClose = context.AfterFunc(ctx, func() { _ = out.Close() })
	if stderrSink == nil {
		stderrSink = p.stderr
	}
	go func() { _, _ = io.Copy(stderrSink, errPipe); close(p.errDone) }()
	go func() { p.waitErr = cmd.Wait(); close(p.done) }()
	return p, nil
}
func (p *logProcess) close() {
	p.closeOnce.Do(func() {
		p.cancel()
		_ = p.stdout.Close()
		_ = p.stderrPipe.Close()
		_ = p.cmd.Process.Kill()
		<-p.done
		<-p.errDone
		p.stopClose()
	})
}

func (p *logProcess) drainStderr() {
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-p.errDone:
	case <-timer.C:
	case <-p.ctx.Done():
	}
}
func (r LogRunner) readCapped(ctx context.Context, inv Invocation, cap int, timeout time.Duration) (int, string, string, error) {
	deadline, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	p, e := r.spawn(deadline, inv)
	if e != nil {
		return 0, "", "", e
	}
	defer p.close()
	ring := &tailRing{cap: cap}
	_, readErr := io.CopyBuffer(ring, p.stdout, make([]byte, 64*1024))
	<-p.done
	if deadline.Err() != nil {
		if ctx.Err() != nil {
			return 0, "", "", ctx.Err()
		}
		return 0, "", "", core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("%s logs timed out after %ds", inv.Program, uint64(timeout/time.Second))}
	}
	if readErr != nil {
		return 0, "", "", core.Error{Kind: core.Internal, Detail: inv.Program + ": " + readErr.Error()}
	}
	p.drainStderr()
	status := 0
	if p.waitErr != nil {
		var exit *exec.ExitError
		if errors.As(p.waitErr, &exit) {
			status = exit.ExitCode()
		} else {
			return 0, "", "", core.Error{Kind: core.Internal, Detail: inv.Program + ": " + p.waitErr.Error()}
		}
	}
	raw, truncated := ring.snapshot()
	text := lossyUTF8(raw)
	if truncated {
		cut := 0
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			cut = i + 1
		}
		text = fmt.Sprintf("[otto: output truncated to the last %d bytes]\n%s", cap, text[cut:])
	}
	stderr, _ := p.stderr.snapshot()
	return status, text, lossyUTF8(stderr), nil
}
func (r LogRunner) follow(ctx context.Context, inv Invocation) (io.ReadCloser, error) {
	p, e := r.spawn(ctx, inv)
	if e != nil {
		return nil, e
	}
	return &logStream{process: p}, nil
}

type logStream struct {
	process  *logProcess
	mu       sync.Mutex
	closed   atomic.Bool
	finished bool
	tail     *strings.Reader
}

func (s *logStream) Close() error {
	s.closed.Store(true)
	s.process.close()
	s.mu.Lock()
	s.mu.Unlock()
	return nil
}
func (s *logStream) Read(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(b) == 0 {
		return 0, nil
	}
	if s.closed.Load() {
		return 0, io.EOF
	}
	if s.tail != nil {
		return s.tail.Read(b)
	}
	if s.finished {
		return 0, io.EOF
	}
	n, e := s.process.stdout.Read(b)
	if n > 0 {
		return n, nil
	}
	if e != io.EOF {
		if e != nil {
			s.finished = true
			s.process.close()
			if s.closed.Load() || s.process.ctx.Err() != nil {
				return 0, io.EOF
			}
		}
		return n, e
	}
	s.finished = true
	s.process.drainStderr()
	raw, _ := s.process.stderr.snapshot()
	tail := Redact(strings.TrimSpace(lossyUTF8(raw)))
	s.process.close()
	if s.closed.Load() || tail == "" {
		return 0, io.EOF
	}
	s.tail = strings.NewReader("\n[kubectl] " + tail + "\n")
	return s.tail.Read(b)
}
