package scripts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	Timeout              = 10 * time.Second
	MaxConcurrent        = 4
	OutputCap     int64  = 32 * 1024 * 1024
	MemoryCap     uint64 = 512 * 1024 * 1024
)

var ErrClosed = errors.New("script supervisor is closed")

// Source admission is daemon-wide, including separately constructed hosts.
var processSlots = make(chan struct{}, MaxConcurrent)

// Options is trusted host configuration, never fields accepted from API jobs.
// New/Options are for unconfined synthetic peers only. Production composition
// must accept ConfinedRunner, constructed with NewConfined.
type Options struct {
	Executable         string
	Arguments          []string
	TemporaryDirectory string
}
type Runner struct {
	executable         string
	arguments          []string
	temporaryDirectory string
	confined           *confinedLaunch
	started            func(runnerStarted) func()
	reaped             func(runnerReaped)
	timeout            time.Duration
	mu                 sync.Mutex
	closed             bool
	closing            chan struct{}
	runs               sync.WaitGroup
}

func New(options Options) (*Runner, error) {
	if !filepath.IsAbs(options.Executable) {
		return nil, errors.New("script executable must be an absolute owned path")
	}
	arguments := append([]string(nil), options.Arguments...)
	if len(arguments) == 0 {
		arguments = []string{"apiclient-script"}
	}
	return &Runner{executable: options.Executable, arguments: arguments, temporaryDirectory: options.TemporaryDirectory, timeout: Timeout, closing: make(chan struct{})}, nil
}

// Close cancels queued/running calls and joins their kill, pipe and Wait cleanup.
func (runner *Runner) Close() error {
	runner.mu.Lock()
	if !runner.closed {
		runner.closed = true
		close(runner.closing)
	}
	runner.mu.Unlock()
	runner.runs.Wait()
	return nil
}
func (runner *Runner) Run(ctx context.Context, job Job) (Outcome, error) {
	runner.mu.Lock()
	if runner.closed {
		runner.mu.Unlock()
		return Outcome{}, ErrClosed
	}
	runner.runs.Add(1)
	runner.mu.Unlock()
	defer runner.runs.Done()
	if runner.confined != nil {
		if err := ctx.Err(); err != nil {
			return Outcome{}, err
		}
		if err := runner.confined.validateArtifacts(); err != nil {
			return Outcome{}, fmt.Errorf("script confinement configuration: %w", err)
		}
	}
	select {
	case processSlots <- struct{}{}:
	case <-ctx.Done():
		return Outcome{}, ctx.Err()
	case <-runner.closing:
		return Outcome{}, ErrClosed
	}
	// Recheck after a simultaneous cancellation/admission; a canceled queued call
	// must never spawn simply because both select branches became ready.
	defer func() { <-processSlots }()
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	select {
	case <-runner.closing:
		return Outcome{}, ErrClosed
	default:
	}
	payload, err := json.Marshal(job)
	if err != nil {
		return failed("script encode failed: " + err.Error()), nil
	}
	private, err := os.MkdirTemp(runner.temporaryDirectory, "otto-script-job-")
	if err != nil {
		return failed("script runner failed to start: " + sourceIOError(err)), nil
	}
	defer os.RemoveAll(private)
	command, err := runner.commandFor(private)
	if err != nil {
		return failed("script runner failed to start: " + err.Error()), nil
	}
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return failed("script runner failed to start: " + sourceIOError(err)), nil
	}
	defer null.Close()
	command.Stderr = null
	prepareProcess(command)
	stdin, err := command.StdinPipe()
	if err != nil {
		return failed("script runner has no stdio"), nil
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return failed("script runner has no stdio"), nil
	}
	if err = command.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return failed("script runner failed to start: " + sourceIOError(err)), nil
	}

	waitChild := runner.observeOwnedChild(command)
	exited, joinExit, err := observeExit(command)
	if err != nil {
		killProcess(command)
		_ = stdin.Close()
		_ = stdout.Close()
		_ = waitChild()
		return failed("script runner I/O failed: " + sourceIOError(err)), nil
	}
	defer joinExit()
	type exchange struct {
		raw     []byte
		readErr error
	}
	ioDone := make(chan exchange, 1)
	go func() {
		// Preserve source ordering. Only this goroutine touches job I/O; it never
		// reaps. Child exit observations also never reap: Run is the sole Wait owner.
		_, _ = stdin.Write(payload)
		_ = stdin.Close()
		raw, readErr := io.ReadAll(io.LimitReader(stdout, OutputCap))
		_ = stdout.Close()
		ioDone <- exchange{raw: raw, readErr: readErr}
	}()
	timer := time.NewTimer(runner.timeout)
	defer timer.Stop()
	var result *exchange
	completedExit := false
	stop := func() {
		// No Wait has occurred, even when the child already exited. Its process
		// group identity is retained until the following sole, synchronous Wait.
		killProcess(command)
		_ = stdin.Close()
		_ = stdout.Close()
		if result == nil {
			value := <-ioDone
			result = &value
		}
		joinExit()
		_ = waitChild()
	}
	for {
		if result != nil && completedExit {
			waitErr := waitChild()
			if err := ctx.Err(); err != nil {
				return Outcome{}, err
			}
			select {
			case <-runner.closing:
				return Outcome{}, ErrClosed
			default:
			}
			if result.readErr != nil {
				return failed("script runner I/O failed: " + sourceIOError(result.readErr)), nil
			}
			if waitErr != nil {
				if command.ProcessState != nil && command.ProcessState.ExitCode() == 86 {
					return failed("script stopped: it used more than 512 MiB of memory"), nil
				}
				return failed(fmt.Sprintf("script runner failed (%s) — the script may have exhausted memory", sourceExitStatus(command))), nil
			}
			out, err := DecodeOutcome(result.raw)
			if err != nil {
				return failed("script outcome parse failed: " + err.Error()), nil
			}
			return out, nil
		}
		select {
		case value := <-ioDone:
			result = &value
			ioDone = nil
		case err := <-exited:
			if err != nil {
				stop()
				return failed("script runner I/O failed: " + sourceIOError(err)), nil
			}
			completedExit = true
			exited = nil
		case <-ctx.Done():
			stop()
			return Outcome{}, ctx.Err()
		case <-runner.closing:
			stop()
			return Outcome{}, ErrClosed
		case <-timer.C:
			stop()
			return failed(fmt.Sprintf("script timed out after %d s and was stopped", int64(runner.timeout/time.Second))), nil
		}
	}
}
