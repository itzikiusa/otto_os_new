// Package k8s ports the Kubernetes console through direct kubectl processes.
// No command is inferred from the current cluster; callers provide saved state.
package k8s

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"otto/internal/awsenv"
	"otto/internal/core"
	"otto/internal/redact"
	"otto/internal/serdejson"
)

const DefaultTimeout = 30 * time.Second
const RequestTimeout = "20s"
const NotInstalledMessageKubectl = "kubectl not installed — open the Kubernetes module to install it"
const CredentialsRejectedMessage = "credentials rejected — re-authenticate (e.g. aws sso login), then Refresh"

type CLIOutput struct {
	Status         int
	Stdout, Stderr string
	DurationMS     uint64
}
type Invocation struct {
	Program   string
	Args      []string
	Env       [][2]string
	Timeout   time.Duration
	Stdin     []byte
	StdoutCap *int
}
type Executor interface {
	Execute(context.Context, Invocation) (CLIOutput, error)
}
type OSExecutor struct{ Environment []string }

type cappedWriter struct {
	mu     sync.Mutex
	buffer bytes.Buffer
	cap    int
	kill   func()
	capped bool
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := w.cap - w.buffer.Len()
	if n < 0 {
		n = 0
	}
	if n > len(p) {
		n = len(p)
	}
	w.buffer.Write(p[:n])
	if w.buffer.Len() >= w.cap && !w.capped {
		w.capped = true
		if w.kill != nil {
			w.kill()
		}
	}
	return len(p), nil
}
func (x OSExecutor) Execute(ctx context.Context, inv Invocation) (CLIOutput, error) {
	start := time.Now()
	deadline, cancel := context.WithTimeout(ctx, inv.Timeout)
	defer cancel()
	cmd := exec.CommandContext(deadline, inv.Program, inv.Args...)
	cmd.WaitDelay = time.Second
	environment := x.Environment
	if environment == nil {
		environment = os.Environ()
	}
	cmd.Env = awsenv.ApplyInherited(environment, inv.Env)
	if inv.Stdin != nil {
		cmd.Stdin = bytes.NewReader(inv.Stdin)
	}
	var stdout, stderr bytes.Buffer
	var limited, cappedErr *cappedWriter
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if inv.StdoutCap != nil {
		limited = &cappedWriter{cap: *inv.StdoutCap, kill: func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		}}
		cappedErr = &cappedWriter{cap: 64 * 1024}
		cmd.Stdout = limited
		cmd.Stderr = cappedErr
	}
	if e := cmd.Start(); e != nil {
		return CLIOutput{}, SpawnError(inv.Program, e)
	}
	e := cmd.Wait()
	if deadline.Err() != nil {
		if ctx.Err() != nil {
			return CLIOutput{}, ctx.Err()
		}
		return CLIOutput{}, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("%s timed out after %ds", inv.Program, uint64(inv.Timeout/time.Second))}
	}
	status := 0
	if e != nil {
		var exit *exec.ExitError
		if errors.As(e, &exit) {
			status = exit.ExitCode()
		} else {
			return CLIOutput{}, core.Error{Kind: core.Internal, Detail: inv.Program + ": " + e.Error()}
		}
	}
	out, errout := stdout.Bytes(), stderr.Bytes()
	if limited != nil {
		out = limited.buffer.Bytes()
		errout = cappedErr.buffer.Bytes()
		if limited.capped {
			status = 0
		}
	}
	return CLIOutput{Status: status, Stdout: lossyUTF8(out), Stderr: lossyUTF8(errout), DurationMS: uint64(time.Since(start) / time.Millisecond)}, nil
}
func SpawnError(program string, e error) error {
	if errors.Is(e, os.ErrNotExist) {
		return core.Error{Kind: core.Invalid, Detail: NotInstalledMessage(program)}
	}
	return core.Error{Kind: core.Internal, Detail: "spawn " + program + ": " + e.Error()}
}
func NotInstalledMessage(program string) string {
	tool := filepath.Base(program)
	if tool == "kubectl" {
		return NotInstalledMessageKubectl
	}
	return tool + " not installed — open the Kubernetes module to install it"
}
func IsUnauthorizedStderr(stderr string) bool {
	lower := asciiLower(stderr)
	return strings.Contains(lower, "(unauthorized)") || strings.Contains(lower, "you must be logged in") || strings.Contains(lower, "error: unauthorized") || strings.Contains(lower, "unauthorized:")
}
func IsCredentialsRejected(e error) bool {
	var v core.Error
	return errors.As(e, &v) && v.Kind == core.Invalid && strings.HasPrefix(v.Detail, CredentialsRejectedMessage)
}
func ShouldReauth(e error, hasHook bool) bool { return hasHook && IsCredentialsRejected(e) }
func FirstMeaningfulLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}
func tailLines(s string, n int) string {
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
func ClassifyFailure(program, stderr string) error {
	first := FirstMeaningfulLine(stderr)
	lower := asciiLower(first)
	if IsUnauthorizedStderr(stderr) {
		return core.Error{Kind: core.Invalid, Detail: CredentialsRejectedMessage + ": " + Redact(first)}
	}
	if strings.Contains(lower, "forbidden") {
		return core.Error{Kind: core.Forbidden, Detail: "cluster RBAC: " + Redact(first)}
	}
	if strings.Contains(lower, "(notfound)") || strings.Contains(lower, "not found") && strings.Contains(lower, "error from server") {
		return core.Error{Kind: core.NotFound, Detail: Redact(first)}
	}
	if strings.Contains(lower, "executable file not found") || strings.Contains(lower, "command not found") {
		return core.Error{Kind: core.Invalid, Detail: NotInstalledMessage(program)}
	}
	tail := Redact(tailLines(stderr, 6))
	tool := filepath.Base(program)
	if tail == "" {
		return core.Error{Kind: core.Invalid, Detail: tool + " failed"}
	}
	return core.Error{Kind: core.Invalid, Detail: tool + ": " + tail}
}
func Redact(s string) string { return StripAWSKeys(redact.RedactText(s).Value) }
func StripAWSKeys(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); {
		if i+20 <= len(s) && (strings.HasPrefix(s[i:], "AKIA") || strings.HasPrefix(s[i:], "ASIA")) {
			key := true
			for _, b := range []byte(s[i+4 : i+20]) {
				if !(b >= 'A' && b <= 'Z' || b >= '0' && b <= '9') {
					key = false
					break
				}
			}
			if key && (i+20 == len(s) || !asciiAlnum(s[i+20])) {
				out.WriteString("[redacted]")
				i += 20
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}
func asciiAlnum(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9'
}
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
func asciiUpper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - ('a' - 'A')
		}
	}
	return string(b)
}
func BaseArgsStream(c Cluster) []string {
	args := []string{}
	if c.KubeconfigPath != nil {
		if path := strings.TrimSpace(*c.KubeconfigPath); path != "" {
			args = append(args, "--kubeconfig", path)
		}
	}
	return append(args, "--context", c.ContextName)
}
func BaseArgs(c Cluster) []string {
	return append(BaseArgsStream(c), "--request-timeout", RequestTimeout)
}

type Kubectl struct {
	Program          string
	Base, BaseStream []string
	Env              [][2]string
	Executor         Executor
	Reauth           func(context.Context) (*Kubectl, error)
}

func NewKubectl(program string, cluster Cluster, env [][2]string) *Kubectl {
	return &Kubectl{Program: program, Base: BaseArgs(cluster), BaseStream: BaseArgsStream(cluster), Env: env}
}
func (k *Kubectl) Argv(args ...string) []string {
	return append(append([]string{}, k.Base...), args...)
}
func (k *Kubectl) ArgvStream(args ...string) []string {
	return append(append([]string{}, k.BaseStream...), args...)
}
func (k *Kubectl) execute(ctx context.Context, args []string, timeout time.Duration, cap *int) (CLIOutput, error) {
	executor := k.Executor
	if executor == nil {
		executor = OSExecutor{}
	}
	return executor.Execute(ctx, Invocation{Program: k.Program, Args: k.Argv(args...), Env: k.Env, Timeout: timeout, StdoutCap: cap})
}
func (k *Kubectl) Run(ctx context.Context, args ...string) (CLIOutput, error) {
	return k.RunTimeout(ctx, args, DefaultTimeout)
}
func (k *Kubectl) RunTimeout(ctx context.Context, args []string, timeout time.Duration) (CLIOutput, error) {
	return k.runChecked(ctx, args, timeout, nil)
}
func (k *Kubectl) RunTimeoutCapped(ctx context.Context, args []string, timeout time.Duration, cap int) (CLIOutput, error) {
	return k.runChecked(ctx, args, timeout, &cap)
}
func (k *Kubectl) runChecked(ctx context.Context, args []string, timeout time.Duration, cap *int) (CLIOutput, error) {
	once := func(k *Kubectl) (CLIOutput, error) {
		out, e := k.execute(ctx, args, timeout, cap)
		if e == nil && out.Status != 0 {
			e = ClassifyFailure(k.Program, out.Stderr)
		}
		return out, e
	}
	out, e := once(k)
	if ShouldReauth(e, k.Reauth != nil) {
		fresh, refreshErr := k.Reauth(ctx)
		if refreshErr != nil {
			return CLIOutput{}, refreshErr
		}
		return once(fresh)
	}
	return out, e
}
func (k *Kubectl) RunTolerant(ctx context.Context, args []string, timeout time.Duration) (CLIOutput, error) {
	authFailure := func(program string, out CLIOutput) error {
		if out.Status == 0 {
			return nil
		}
		e := ClassifyFailure(program, out.Stderr)
		if IsCredentialsRejected(e) || strings.Contains(asciiLower(out.Stderr), "forbidden") {
			return e
		}
		return nil
	}
	out, e := k.execute(ctx, args, timeout, nil)
	if e != nil {
		return out, e
	}
	e = authFailure(k.Program, out)
	if ShouldReauth(e, k.Reauth != nil) {
		fresh, refreshErr := k.Reauth(ctx)
		if refreshErr != nil {
			return CLIOutput{}, refreshErr
		}
		out, e = fresh.execute(ctx, args, timeout, nil)
		if e != nil {
			return out, e
		}
		return out, authFailure(fresh.Program, out)
	}
	return out, e
}
func (k *Kubectl) JSON(ctx context.Context, args ...string) (any, error) {
	out, e := k.Run(ctx, args...)
	if e != nil {
		return nil, e
	}
	return ParseJSON(out.Stdout)
}
func ParseJSON(stdout string) (any, error) {
	raw := strings.TrimSpace(stdout)
	if raw == "" {
		return map[string]any{}, nil
	}
	normalized, e := serdejson.ParseValue([]byte(raw))
	if e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "kubectl returned invalid JSON: " + e.Error()}
	}
	decoder := json.NewDecoder(bytes.NewReader(normalized))
	decoder.UseNumber()
	var v any
	if e = decoder.Decode(&v); e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "kubectl returned invalid JSON: " + e.Error()}
	}
	return v, nil
}
