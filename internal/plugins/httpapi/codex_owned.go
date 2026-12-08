package httpapi

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"otto/internal/ownedcommand"
	"otto/internal/plugins/protocol"
)

type codexExecutor interface {
	Run(context.Context, ownedcommand.Command) (ownedcommand.Output, error)
	Close(context.Context) error
}
type codexExecutorFactory func(context.Context, ownedcommand.ExecutorOptions) (codexExecutor, error)
type codexLease struct {
	executor        codexExecutor
	scratch, result string
}
type codexCloseAttempt struct {
	done chan struct{}
	err  error
}

// CodexRuntime retains the original command owner AND result directory until
// descendant retirement, sole Wait and capture joins have all been proved. This
// deliberately corrects source's direct-child-only kill_on_drop leak on cancel.
// The Claude orchestrator remains borrowed and is never closed here.
type CodexRuntime struct {
	life                context.Context
	cancel              context.CancelFunc
	config              HeadlessAgents
	factory             codexExecutorFactory
	mu                  sync.Mutex
	closing, unproved   bool
	joined              bool
	terminalReported    bool
	terminalDiagnostics []error
	remove              func(string) error
	running             sync.WaitGroup
	done                chan struct{}
	closeOnce           sync.Once
	attempt             *codexCloseAttempt
	leases              map[*codexLease]struct{}
}

// WithOwnedCodex is inert: it captures configuration, but creates no directory,
// process inspector or child until a request is admitted by the actual host.
func WithOwnedCodex(parent context.Context, runner HeadlessAgents) (HeadlessAgents, error) {
	return withOwnedCodex(parent, runner, func(ctx context.Context, o ownedcommand.ExecutorOptions) (codexExecutor, error) {
		return ownedcommand.NewExecutor(ctx, o)
	})
}
func withOwnedCodex(parent context.Context, runner HeadlessAgents, factory codexExecutorFactory) (HeadlessAgents, error) {
	if parent == nil || factory == nil {
		return runner, errors.New("Codex runtime requires an owner lifetime and executor")
	}
	if err := parent.Err(); err != nil {
		return runner, err
	}
	if runner.Codex != nil {
		return runner, errors.New("Codex runtime already has an owner")
	}
	environment, _ := runner.codexEnvironment()
	runner.Env = environment
	if runner.TempDir == "" {
		runner.TempDir = os.TempDir()
	}
	life, cancel := context.WithCancel(parent)
	config := runner
	config.Env = append([]string{}, runner.Env...)
	runtime := &CodexRuntime{life: life, cancel: cancel, config: config, factory: factory, done: make(chan struct{}), leases: map[*codexLease]struct{}{}, remove: os.Remove}
	runner.Codex = runtime
	return runner, nil
}
func (r HeadlessAgents) Close(ctx context.Context) error {
	if r.Codex == nil {
		return nil
	}
	return r.Codex.Close(ctx)
}
func (r *CodexRuntime) run(ctx context.Context, req protocol.AgentRunRequest) (string, error) {
	if ctx == nil {
		return "", upstream("codex exec requires a request context")
	}
	r.mu.Lock()
	if r.closing || r.life.Err() != nil {
		r.mu.Unlock()
		return "", upstream("Codex runtime is closed")
	}
	if r.unproved {
		r.mu.Unlock()
		return "", ownedcommand.OwnershipError{Err: errors.New("retained Codex child ownership remains unproved")}
	}
	r.running.Add(1)
	r.mu.Unlock()
	defer r.running.Done()
	ctx, cancel := context.WithTimeout(ctx, protocol.CodexRunTimeout)
	defer cancel()
	linked := make(chan struct{})
	stop := context.AfterFunc(r.life, func() { defer close(linked); cancel() })
	defer func() {
		if !stop() {
			<-linked
		}
	}()
	if err := ctx.Err(); err != nil {
		return "", codexContextError(err)
	}
	scratch, err := os.MkdirTemp(r.config.TempDir, "otto-plugin-codex-owner-")
	if err != nil {
		return "", upstream("create codex result file: " + err.Error())
	}
	if !strings.HasPrefix(scratch, string(os.PathSeparator)) {
		hostCwd, e := os.Getwd()
		if e != nil {
			_ = os.Remove(scratch)
			return "", upstream("create codex result file: " + e.Error())
		}
		scratch = hostCwd + string(os.PathSeparator) + scratch
	}
	lease := &codexLease{scratch: scratch}
	// Register before any child can start. Close first joins admitted requests,
	// then retries every retained lease with its original executor and paths.
	r.mu.Lock()
	r.leases[lease] = struct{}{}
	r.mu.Unlock()
	result, err := os.CreateTemp(scratch, "otto-plugin-codex-*.txt")
	if err != nil {
		return "", r.finish(lease, upstream("create codex result file: "+err.Error()))
	}
	lease.result = result.Name()
	if err = result.Close(); err != nil {
		return "", r.finish(lease, upstream("close codex result file: "+err.Error()))
	}
	environment, binary := r.config.codexEnvironment()
	args := []string{"exec", "--skip-git-repo-check", "--sandbox", "read-only", "--output-last-message", lease.result}
	if req.Model != nil && strings.TrimSpace(*req.Model) != "" {
		args = append(args, "--model", strings.TrimSpace(*req.Model))
	}
	args = append(args, "--", req.Prompt)
	cwd := "."
	if req.Cwd != nil {
		cwd = *req.Cwd
	}
	cmd, err := prepareCodexCommand(ctx, binary, args, cwd, environment)
	if err != nil {
		return "", r.finish(lease, upstream("spawn "+binary+": "+err.Error()))
	}
	lease.executor, err = r.factory(r.life, ownedcommand.ExecutorOptions{Environment: environment, TempDir: scratch})
	if err != nil {
		return "", r.finish(lease, upstream("spawn "+binary+": "+err.Error()))
	}
	stderr := &prefixBuffer{limit: 64 * 1024}
	out, runErr := lease.executor.Run(ctx, ownedcommand.Command{Program: cmd.Path, Argv0: cmd.Args[0], Args: cmd.Args[1:], Dir: cmd.Dir, WaitDelay: cmd.WaitDelay, IgnoreStdout: true, Stderr: stderr, Consume: func(*os.File, *os.File) ([]byte, []byte, error) { return nil, nil, nil }})
	var unproved interface{ UnprovedChildOwnership() }
	if errors.As(runErr, &unproved) {
		r.mu.Lock()
		r.unproved = true
		r.mu.Unlock()
		return "", runErr
	}
	if ctx.Err() != nil {
		return "", r.finish(lease, codexContextError(ctx.Err()))
	}
	if runErr != nil {
		stage := "spawn " + binary + ": "
		var operation ownedcommand.OperationError
		if errors.As(runErr, &operation) && operation.Stage == "wait" {
			stage = "codex exec: "
		}
		return "", r.finish(lease, upstream(stage+runErr.Error()))
	}
	raw, _ := os.ReadFile(lease.result)
	text := ""
	if utf8.Valid(raw) {
		text = string(raw)
	}
	if out.ExitCode != 0 && strings.TrimSpace(text) == "" {
		status := codexStatus{code: out.ExitCode, state: out.ProcessState}
		return "", r.finish(lease, upstream(codexFailureDetail(codexExitDisplay(status), stderr.data)))
	}
	if err = r.finish(lease, nil); err != nil {
		return "", err
	}
	return text, nil
}
func codexContextError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return upstream("codex exec timed out")
	}
	return upstream("codex exec canceled: " + err.Error())
}

type codexStatus struct {
	code  int
	state *os.ProcessState
}

func (s codexStatus) ExitCode() int { return s.code }
func (s codexStatus) Sys() any {
	if s.state != nil {
		return s.state.Sys()
	}
	return nil
}

// Called only by the admitted request or the post-request Close worker.
// Executor.Close also joins its lifetime callbacks after a proved Run.
func (r *CodexRuntime) finish(lease *codexLease, failure error) error {
	if lease.executor != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := lease.executor.Close(ctx)
		cancel()
		if err != nil {
			r.mu.Lock()
			r.unproved = true
			r.mu.Unlock()
			return errors.Join(failure, err)
		}
	}
	var cleanup error
	if lease.result != "" {
		if err := r.remove(lease.result); err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanup = CodexCleanupDiagnostic{Path: lease.result, Err: err}
		}
	}
	if cleanup == nil {
		if err := r.remove(lease.scratch); err != nil && !errors.Is(err, os.ErrNotExist) {
			cleanup = CodexCleanupDiagnostic{Path: lease.scratch, Err: err}
		}
	}
	r.mu.Lock()
	delete(r.leases, lease)
	if cleanup != nil {
		r.terminalDiagnostics = append(r.terminalDiagnostics, cleanup)
	}
	r.mu.Unlock()
	if cleanup != nil {
		return errors.Join(failure, cleanup)
	}
	return failure
}

// A waiter deadline never abandons an active cleanup worker. Failed proof keeps
// every original executor/result lease, and a later Close retries those owners.
func (r *CodexRuntime) Close(ctx context.Context) error {
	if ctx == nil {
		return errors.New("Codex Close requires a waiter context")
	}
	r.mu.Lock()
	if r.joined {
		r.mu.Unlock()
		return nil
	}
	r.closing = true
	r.cancel()
	r.closeOnce.Do(func() { go func() { r.running.Wait(); close(r.done) }() })
	attempt := r.attempt
	if attempt != nil {
		select {
		case <-attempt.done:
			if attempt.err == nil {
				r.mu.Unlock()
				return nil
			}
			attempt = nil
		default:
		}
	}
	if attempt == nil {
		attempt = &codexCloseAttempt{done: make(chan struct{})}
		r.attempt = attempt
		go r.retire(attempt)
	}
	r.mu.Unlock()
	select {
	case <-attempt.done:
		return attempt.err
	case <-ctx.Done():
		return ownedcommand.OwnershipError{Err: ctx.Err()}
	}
}
func (r *CodexRuntime) retire(attempt *codexCloseAttempt) {
	<-r.done
	r.mu.Lock()
	leases := make([]*codexLease, 0, len(r.leases))
	for lease := range r.leases {
		leases = append(leases, lease)
	}
	r.mu.Unlock()
	var failure error
	for _, lease := range leases {
		err := r.finish(lease, nil)
		var diagnostic CodexCleanupDiagnostic
		if err != nil && !errors.As(err, &diagnostic) {
			failure = errors.Join(failure, err)
		}
	}
	r.mu.Lock()
	if len(r.leases) == 0 {
		r.joined = true
		if !r.terminalReported {
			failure = errors.Join(append([]error{failure}, r.terminalDiagnostics...)...)
			r.terminalReported = true
		}
	}
	attempt.err = failure
	close(attempt.done)
	r.mu.Unlock()
}

// CodexCleanupDiagnostic records terminal private-artifact I/O after positive
// native/capture/callback join proof. The path remains intact for inspection;
// it never authorizes recursive deletion or implies a live child lease.
type CodexCleanupDiagnostic struct {
	Path string
	Err  error
}

func (e CodexCleanupDiagnostic) Error() string {
	return "Codex private artifact " + e.Path + " cleanup: " + e.Err.Error()
}
func (e CodexCleanupDiagnostic) Unwrap() error { return e.Err }
func (r *CodexRuntime) ShutdownComplete() bool {
	if r == nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.joined
}
