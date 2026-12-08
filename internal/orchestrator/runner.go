//go:build darwin || linux

package orchestrator

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/e2eprotocol"
	"otto/internal/pty"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	pollInterval       = 250 * time.Millisecond
	startupWait        = 20 * time.Second
	startupSettle      = 600 * time.Millisecond
	pasteToEnter       = 200 * time.Millisecond
	promptWriteTimeout = 120 * time.Second
	attemptHardCap     = time.Hour
	maxAttempts        = 3
	retryBackoff       = 3 * time.Second
)

type runnerTiming struct{ poll, startup, settle, pasteToEnter, write, hardCap, backoff time.Duration }

func sourceTiming() runnerTiming {
	return runnerTiming{pollInterval, startupWait, startupSettle, pasteToEnter, promptWriteTimeout, attemptHardCap, retryBackoff}
}

type RunnerOptions struct {
	// OfflineE2E is captured only from the source explicit host opt-in.
	OfflineE2E  bool
	Binary      string
	PrefixArgs  []string
	Env         [][2]string
	Roots       transcript.TranscriptRoots
	Home        string
	Lifecycle   context.Context
	ScratchRoot string
}
type Runner struct {
	options RunnerOptions
	timing  runnerTiming
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	closed  bool
	turns   sync.WaitGroup
}

func NewRunner(options RunnerOptions) (*Runner, error) {
	if strings.TrimSpace(options.Binary) == "" {
		return nil, errors.New("Claude binary is required")
	}
	if options.Home == "" {
		return nil, errors.New("Claude home must be resolved by the host")
	}
	if options.Lifecycle == nil {
		return nil, errors.New("runner lifecycle is required")
	}
	options.PrefixArgs = append([]string{}, options.PrefixArgs...)
	options.Env = append([][2]string{}, options.Env...)
	options.Roots.Claude = append([]transcript.Root{}, options.Roots.Claude...)
	ctx, cancel := context.WithCancel(options.Lifecycle)
	return &Runner{options: options, timing: sourceTiming(), ctx: ctx, cancel: cancel}, nil
}
func (r *Runner) Close() { r.mu.Lock(); r.closed = true; r.cancel(); r.mu.Unlock(); r.turns.Wait() }
func (r *Runner) RunPrompt(ctx context.Context, prompt, cwd string, model *string, noProgress time.Duration) (string, error) {
	return r.RunPromptMode(ctx, prompt, cwd, model, noProgress, FullTools)
}
func (r *Runner) beginTurn(ctx context.Context) (context.Context, func(), error) {
	if e := ctx.Err(); e != nil {
		return nil, nil, e
	}
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		return nil, nil, errors.New("Claude runner is closed")
	}
	r.turns.Add(1)
	r.mu.Unlock()
	turnCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	return turnCtx, func() { stop(); cancel(); r.turns.Done() }, nil
}
func (r *Runner) RunPromptMode(ctx context.Context, prompt, cwd string, model *string, noProgress time.Duration, mode TurnMode) (string, error) {
	ctx, done, e := r.beginTurn(ctx)
	if e != nil {
		return "", e
	}
	defer done()
	if r.options.OfflineE2E {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		return e2eprotocol.Reply(prompt), nil
	}
	return r.runOwned(ctx, prompt, cwd, model, noProgress, mode)
}
func (r *Runner) runOwned(ctx context.Context, prompt, cwd string, model *string, noProgress time.Duration, mode TurnMode) (string, error) {
	if real, e := filepath.EvalSymlinks(cwd); e == nil {
		if absolute, e := filepath.Abs(real); e == nil {
			cwd = absolute
		} else {
			cwd = real
		}
	}
	var last error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		sid, e := newSessionID()
		if e != nil {
			return "", e
		}
		args := append(append([]string{}, r.options.PrefixArgs...), TurnArgs(sid, model, mode)...)
		program, args := Confine(r.options.Binary, args, cwd, r.options.Home, mode)
		// Spawn is owned synchronously: cancellation cannot abandon an in-flight
		// fork and leak the returned handle. Go's scheduler keeps other turns live.
		handle, e := pty.Spawn(pty.CommandSpec{Program: program, Args: args, CWD: &cwd, Env: r.options.Env})
		if e != nil {
			return "", e
		}
		reply, driveErr := r.drive(ctx, handle, prompt, cwd, sid, noProgress)
		closeErr := closeTurn(handle)
		if e := ctx.Err(); e != nil {
			return "", e
		}
		if closeErr != nil {
			return "", closeErr
		}
		if driveErr == nil {
			return reply, nil
		}
		last = driveErr
		var domain core.Error
		if errors.As(driveErr, &domain) && domain.Kind == core.Upstream && strings.HasPrefix(domain.Detail, "agent error:") {
			break
		}
		if attempt+1 < maxAttempts {
			if e := pause(ctx, r.timing.backoff); e != nil {
				return "", e
			}
		}
	}
	return "", last
}
func closeTurn(handle *pty.Handle) error {
	_ = handle.Kill()
	_ = handle.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*pty.KillGrace+time.Second)
	defer cancel()
	if _, e := handle.Wait(ctx); e != nil {
		return fmt.Errorf("join Claude PTY: %w", e)
	}
	select {
	case <-handle.OutputClosed():
		return nil
	case <-ctx.Done():
		return fmt.Errorf("join Claude PTY output: %w", ctx.Err())
	}
}
func newSessionID() (string, error) {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", e
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
func pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
func (r *Runner) sessionPath(cwd, sid string) string {
	if path := r.options.Roots.ClaudeSessionFile(cwd, sid); path != nil {
		return *path
	}
	return filepath.Join(transcript.DefaultClaudeRoot(r.options.Home), transcript.EncodeCWD(cwd), sid+".jsonl")
}
func (r *Runner) drive(ctx context.Context, h *pty.Handle, prompt, cwd, sid string, noProgress time.Duration) (string, error) {
	start := time.Now()
	startupDeadline := start.Add(r.timing.startup)
	for {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		if h.HasExited() {
			return "", upstream("claude exited before accepting input (is the claude CLI installed and logged in?)")
		}
		if len(h.Scrollback(1)) > 0 && time.Since(h.LastOutputAt()) >= r.timing.settle {
			break
		}
		if !time.Now().Before(startupDeadline) {
			break
		}
		if e := pause(ctx, r.timing.poll); e != nil {
			return "", e
		}
	}
	if e := h.WriteAsync(ctx, []byte("\x1b[200~"+SanitizePaste(prompt)+"\x1b[201~"), r.timing.write); e != nil {
		return "", e
	}
	if e := pause(ctx, r.timing.pasteToEnter); e != nil {
		return "", e
	}
	if e := h.WriteAsync(ctx, []byte{'\r'}, r.timing.write); e != nil {
		return "", e
	}
	path := r.sessionPath(cwd, sid)
	var tail ReplyTail
	lastPTY, lastProgress := h.LastOutputAt(), time.Now()
	for {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		progressed := false
		if n, e := tail.Poll(path); e == nil {
			if reply := tail.Reply(); reply != nil {
				return *reply, nil
			}
			if api := tail.APIError(); api != nil {
				return "", upstream("agent error: %s", *api)
			}
			progressed = n > 0
		}
		if at := h.LastOutputAt(); at.After(lastPTY) {
			lastPTY = at
			progressed = true
		}
		if progressed {
			lastProgress = time.Now()
		}
		if h.HasExited() {
			if _, e := tail.Poll(path); e == nil {
				if reply := tail.Reply(); reply != nil {
					return *reply, nil
				}
			}
			return "", upstream("claude exited before completing a reply")
		}
		if time.Since(lastProgress) >= noProgress {
			return "", upstream("claude session stuck — no transcript progress for %ds", int64(noProgress/time.Second))
		}
		if time.Since(start) >= r.timing.hardCap {
			return "", upstream("claude session exceeded the 1h hard cap")
		}
		if e := pause(ctx, r.timing.poll); e != nil {
			return "", e
		}
	}
}

func upstream(format string, args ...any) error {
	return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf(format, args...)}
}
