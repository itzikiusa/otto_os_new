// Package aws implements the AWS console's concrete CLI and native-service boundary.
package aws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"otto/internal/aws/install"
	"otto/internal/awsenv"
	"otto/internal/core"
	"otto/internal/redact"
	"otto/internal/serdejson"
)

const DefaultTimeout = 30 * time.Second
const ProbeTimeout = 8 * time.Second
const NotInstalledMessage = "aws CLI not installed — open the AWS module to install it"
const MaxConcurrentChildren = 10
const BackgroundPermits = 6
const InteractivePermits = 4
const SampleWindow = 256

type Lane uint8

const (
	Interactive Lane = iota
	Background
	Stream
)

type laneKey struct{}

func WithLane(ctx context.Context, lane Lane) context.Context {
	return context.WithValue(ctx, laneKey{}, lane)
}
func CurrentLane(ctx context.Context) Lane {
	if lane, ok := ctx.Value(laneKey{}).(Lane); ok {
		return lane
	}
	return Interactive
}

type CLIOutput struct {
	Status         int
	Stdout, Stderr string
	DurationMS     uint64
}

func (o CLIOutput) OK() bool { return o.Status == 0 }

type StderrClass uint8

const (
	LoginRequired StderrClass = iota
	AccessDenied
	Other
)

var expiredPatterns = []string{"ExpiredToken", "ExpiredTokenException", "UnauthorizedSSOTokenError", "Error loading SSO Token", "The SSO session associated with this profile has expired", "Unable to locate credentials", "Token has expired and refresh failed", "The security token included in the request is expired", "InvalidClientTokenId"}
var deniedPatterns = []string{"AccessDenied", "AccessDeniedException", "UnauthorizedOperation", "not authorized to perform"}

func ClassifyStderr(stderr string) StderrClass {
	for _, p := range expiredPatterns {
		if strings.Contains(stderr, p) {
			return LoginRequired
		}
	}
	for _, p := range deniedPatterns {
		if strings.Contains(stderr, p) {
			return AccessDenied
		}
	}
	return Other
}
func asciiAlnum(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}
func awsSecret(w string) bool {
	upper, lower, digit := false, false, false
	for _, c := range w {
		if !asciiAlnum(c) && c != '+' && c != '/' && c != '=' {
			return false
		}
		upper = upper || c >= 'A' && c <= 'Z'
		lower = lower || c >= 'a' && c <= 'z'
		digit = digit || c >= '0' && c <= '9'
	}
	return len(w) == 40 && upper && lower && digit || len(w) >= 100
}
func RedactStderr(stderr string) string {
	parts := strings.Split(redact.RedactText(stderr).Value, " ")
	next := false
	for i, tok := range parts {
		if next && tok != "" {
			parts[i] = "[redacted]"
			next = false
			continue
		}
		bare := strings.TrimFunc(tok, func(c rune) bool { return !asciiAlnum(c) && c != '+' && c != '/' && c != '=' })
		if tok == "--secret-access-key" || tok == "--session-token" || tok == "--secret_access_key" {
			next = true
		} else if awsSecret(bare) {
			parts[i] = strings.ReplaceAll(tok, bare, "[redacted]")
		}
	}
	return strings.Join(parts, " ")
}
func ErrorFor(out CLIOutput) error {
	first := "aws exited with an error"
	for _, line := range strings.Split(out.Stderr, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			first = s
			break
		}
	}
	switch ClassifyStderr(out.Stderr) {
	case LoginRequired:
		return core.Error{Kind: core.Invalid, Detail: "login required: " + RedactStderr(first)}
	case AccessDenied:
		return core.Error{Kind: core.Forbidden, Detail: RedactStderr(first)}
	}
	message := RedactStderr(strings.TrimSpace(out.Stderr))
	if message == "" {
		message = fmt.Sprintf("aws exited with status %d", out.Status)
	}
	runes := []rune(message)
	if len(runes) > 2000 {
		message = string(runes[:2000])
	}
	return core.Error{Kind: core.Invalid, Detail: message}
}
func ParseStdout(stdout string) (any, error) {
	if strings.TrimSpace(stdout) == "" {
		return nil, nil
	}
	v, e := serdejson.ParseValue([]byte(stdout))
	if e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "aws returned non-JSON output: " + e.Error()}
	}
	decoder := json.NewDecoder(bytes.NewReader(v))
	decoder.UseNumber()
	var value any
	if e := decoder.Decode(&value); e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "aws returned non-JSON output: " + e.Error()}
	}
	return value, nil
}

type CLIStats struct {
	Running       int    `json:"running"`
	Queued        uint64 `json:"queued"`
	SpawnedTotal  uint64 `json:"spawned_total"`
	MaxConcurrent int    `json:"max_concurrent"`
	BackgroundMax int    `json:"background_max"`
	WaitMSP50     uint64 `json:"wait_ms_p50"`
	WaitMSP95     uint64 `json:"wait_ms_p95"`
	CallMSP50     uint64 `json:"call_ms_p50"`
	CallMSP95     uint64 `json:"call_ms_p95"`
	Samples       int    `json:"samples"`
	NativeTotal   uint64 `json:"native_total"`
}
type sample struct{ wait, call uint64 }
type Runner struct {
	logger                 *slog.Logger
	foreground, background chan struct{}
	baseEnv                []string
	queued, spawned        atomic.Uint64
	mu                     sync.Mutex
	samples                []sample
}

// A nil base environment means the current process environment at each spawn.
// Private fixtures pass an explicit isolated environment; production shares the
// daemon-wide default runner across all service instances.
func NewRunner(baseEnv []string) *Runner {
	var env []string
	if baseEnv != nil {
		env = append([]string{}, baseEnv...)
	}
	return &Runner{foreground: make(chan struct{}, InteractivePermits), background: make(chan struct{}, BackgroundPermits), baseEnv: env}
}

var defaultRunner = NewRunner(nil)
var nativeCalls atomic.Uint64

func (r *Runner) acquire(ctx context.Context, lane Lane) (func(), error) {
	if lane == Stream {
		return func() {}, nil
	}
	take := func(ch chan struct{}) (func(), error) {
		select {
		case ch <- struct{}{}:
			return func() { <-ch }, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if lane == Background {
		return take(r.background)
	}
	select {
	case r.foreground <- struct{}{}:
		return func() { <-r.foreground }, nil
	default:
	}
	select {
	case r.background <- struct{}{}:
		return func() { <-r.background }, nil
	default:
	}
	select {
	case r.foreground <- struct{}{}:
		return func() { <-r.foreground }, nil
	case r.background <- struct{}{}:
		return func() { <-r.background }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func percentile(sorted []uint64, pct int) uint64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := (pct*len(sorted) + 99) / 100
	return sorted[max(1, min(rank, len(sorted)))-1]
}
func (r *Runner) record(wait, call uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.samples) == SampleWindow {
		copy(r.samples, r.samples[1:])
		r.samples = r.samples[:SampleWindow-1]
	}
	r.samples = append(r.samples, sample{wait, call})
}
func (r *Runner) Stats() CLIStats {
	r.mu.Lock()
	waits, calls := make([]uint64, len(r.samples)), make([]uint64, len(r.samples))
	for i, s := range r.samples {
		waits[i], calls[i] = s.wait, s.call
	}
	r.mu.Unlock()
	sort.Slice(waits, func(i, j int) bool { return waits[i] < waits[j] })
	sort.Slice(calls, func(i, j int) bool { return calls[i] < calls[j] })
	return CLIStats{Running: len(r.foreground) + len(r.background), Queued: r.queued.Load(), SpawnedTotal: r.spawned.Load(), MaxConcurrent: MaxConcurrentChildren, BackgroundMax: BackgroundPermits, WaitMSP50: percentile(waits, 50), WaitMSP95: percentile(waits, 95), CallMSP50: percentile(calls, 50), CallMSP95: percentile(calls, 95), Samples: len(calls), NativeTotal: nativeCalls.Load()}
}

// opOf retains only the source service/operation labels. Remaining argv can
// contain object keys, bucket paths and SQL and must never enter debug logs.
func opOf(args []string) (service, operation string) {
	n := 0
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if n == 0 {
			service = arg
		} else {
			operation = arg
			break
		}
		n++
	}
	return
}
func (r *Runner) debugCall(ctx context.Context, args []string, lane Lane, wait uint64, call *uint64, status any) {
	logger := r.logger
	if logger == nil {
		logger = slog.Default()
	}
	service, operation := opOf(args)
	name := "Interactive"
	if lane == Background {
		name = "Background"
	} else if lane == Stream {
		name = "Stream"
	}
	attrs := []any{"target", "otto_aws::cli", "svc", service, "op", operation, "lane", name, "wait_ms", wait}
	if call != nil {
		attrs = append(attrs, "ms", *call)
	}
	attrs = append(attrs, "status", status)
	logger.DebugContext(ctx, "aws call", attrs...)
}
func (r *Runner) RunRaw(ctx context.Context, program string, args []string, env [][2]string, timeout time.Duration, stdin []byte) (CLIOutput, error) {
	deadline, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	queuedAt := time.Now()
	r.queued.Add(1)
	release, e := r.acquire(deadline, CurrentLane(ctx))
	r.queued.Add(^uint64(0))
	if e != nil {
		r.debugCall(ctx, args, CurrentLane(ctx), uint64(time.Since(queuedAt)/time.Millisecond), nil, "queue-timeout")
		return CLIOutput{}, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("aws timed out after %ds waiting for a free CLI slot (too many AWS calls in flight)", uint64(timeout/time.Second))}
	}
	defer release()
	wait := uint64(time.Since(queuedAt) / time.Millisecond)
	started := time.Now()
	base := r.baseEnv
	if base == nil {
		base = os.Environ()
	}
	childEnv := awsenv.ApplyInherited(base, env)
	resolved, e := install.ResolveProgram(program, childEnv)
	if e != nil {
		if errors.Is(e, os.ErrNotExist) || errors.Is(e, exec.ErrNotFound) {
			return CLIOutput{}, core.Error{Kind: core.Invalid, Detail: NotInstalledMessage}
		}
		return CLIOutput{}, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("spawn %s: %v", program, e)}
	}
	cmd := exec.CommandContext(deadline, resolved, args...)
	cmd.Env = childEnv
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// A killed fixture/CLI cannot leave Wait blocked forever on inherited pipes.
	cmd.WaitDelay = time.Second
	if e := cmd.Start(); e != nil {
		if errors.Is(e, os.ErrNotExist) || errors.Is(e, exec.ErrNotFound) {
			return CLIOutput{}, core.Error{Kind: core.Invalid, Detail: NotInstalledMessage}
		}
		return CLIOutput{}, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("spawn %s: %v", program, e)}
	}
	r.spawned.Add(1)
	e = cmd.Wait()
	ms := uint64(time.Since(started) / time.Millisecond)
	r.record(wait, ms)
	if deadline.Err() != nil {
		r.debugCall(ctx, args, CurrentLane(ctx), wait, &ms, "timeout")
		return CLIOutput{}, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("aws timed out after %ds", uint64(timeout/time.Second))}
	}
	var exit *exec.ExitError
	if e != nil && !errors.As(e, &exit) {
		return CLIOutput{}, core.Error{Kind: core.Internal, Detail: "aws: " + e.Error()}
	}
	r.debugCall(ctx, args, CurrentLane(ctx), wait, &ms, cmd.ProcessState.ExitCode())
	return CLIOutput{Status: cmd.ProcessState.ExitCode(), Stdout: lossyUTF8(stdout.Bytes()), Stderr: lossyUTF8(stderr.Bytes()), DurationMS: ms}, nil
}
func (r *Runner) Run(ctx context.Context, program string, args []string, env [][2]string, timeout time.Duration, stdin []byte) (CLIOutput, error) {
	out, e := r.RunRaw(ctx, program, args, env, timeout, stdin)
	if e != nil {
		return CLIOutput{}, e
	}
	if !out.OK() {
		return CLIOutput{}, ErrorFor(out)
	}
	return out, nil
}
func (r *Runner) RunJSON(ctx context.Context, program string, args []string, env [][2]string, timeout time.Duration) (any, error) {
	out, e := r.Run(ctx, program, args, env, timeout, nil)
	if e != nil {
		return nil, e
	}
	return ParseStdout(out.Stdout)
}
