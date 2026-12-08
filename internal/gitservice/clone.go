package gitservice

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"otto/internal/core"
	"otto/internal/gitcmd"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type cloneProgress struct {
	mu       sync.Mutex
	pending  []byte
	last     string
	callback func(string)
	activity atomic.Int64
}

func (w *cloneProgress) Write(data []byte) (int, error) {
	w.activity.Store(time.Now().UnixNano())
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, value := range data {
		if value == '\n' || value == '\r' {
			w.emit()
		} else if len(w.pending) < StderrCeiling {
			w.pending = append(w.pending, value)
		}
	}
	return len(data), nil
}
func (w *cloneProgress) emit() {
	text := strings.TrimSpace(string(w.pending))
	w.pending = w.pending[:0]
	if text != "" {
		w.last = text
		if w.callback != nil {
			w.callback(text)
		}
	}
}
func (w *cloneProgress) finish() string { w.mu.Lock(); defer w.mu.Unlock(); w.emit(); return w.last }
func (g *LocalGit) Clone(request context.Context, remoteURL, destination string, credential *TransportCredential, progress func(string)) error {
	if err := ValidateRemoteURL(remoteURL); err != nil {
		return err
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return core.Error{Kind: core.Upstream, Detail: "git service is shutting down"}
	}
	g.commands.Add(1)
	g.mu.Unlock()
	defer g.commands.Done()
	ctx, cancel := context.WithCancel(g.lifecycle)
	defer cancel()
	requestDone := make(chan struct{})
	stop := context.AfterFunc(request, func() { defer close(requestDone); cancel() })
	var requestFence sync.Once
	finishRequest := func() {
		requestFence.Do(func() {
			if !stop() {
				<-requestDone
			}
		})
	}
	defer finishRequest()
	cmd := gitcmd.HardenedStdCommand("clone", "--progress", "--", remoteURL, destination)
	cmd.Path = g.options.GitBinary
	if !strings.ContainsRune(cmd.Path, os.PathSeparator) {
		resolved, err := exec.LookPath(cmd.Path)
		if err != nil {
			return core.Error{Kind: core.Internal, Detail: "spawn git clone: " + err.Error()}
		}
		cmd.Path = resolved
	}
	cmd.Args[0] = g.options.GitBinary
	cmd.Dir = g.path
	// Source clone is a deliberate standalone git operation and preserves the
	// user's template/config behavior; supplied credentials still use confined askpass.
	cmd.Env = append(os.Environ(), g.options.Environment...)
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	if credential != nil {
		helper, err := credential.Askpass()
		if err != nil {
			return err
		}
		defer helper.Close()
		cmd.Env = append(cmd.Env, helper.Environment()...)
	}
	output := &cloneProgress{callback: progress}
	output.activity.Store(time.Now().UnixNano())
	cmd.Stderr = output
	cmd.Stdout = nil
	cmd.WaitDelay = 2 * time.Second
	control := newGitStopControl(ctx)
	defer control.cancel()
	finished := make(chan error, 1)
	startDone := make(chan struct{})
	started := false
	go func() {
		err := runGitOwned(cmd, control, func() bool { return false }, finishRequest, func() { started = true; close(startDone) })
		finished <- err
		if !started {
			close(startDone)
		}
	}()
	<-startDone
	if !started {
		return core.Error{Kind: core.Internal, Detail: "spawn git clone: " + (<-finished).Error()}
	}
	idle := g.options.CloneIdleTimeout
	if idle <= 0 {
		idle = environmentSeconds("OTTO_GIT_CLONE_IDLE_SECS", 300)
	}
	ticker := time.NewTicker(min(time.Second, max(time.Millisecond, idle/10)))
	defer ticker.Stop()
	stalled := false
	for {
		select {
		case err := <-finished:
			last := output.finish()
			if stalled {
				return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("git clone stalled: no progress for %gs (last: %s)", idle.Seconds(), StripURLUserinfo(last))}
			}
			if ctx.Err() != nil {
				return core.Error{Kind: core.Upstream, Detail: "git clone cancelled: " + ctx.Err().Error()}
			}
			if err != nil {
				code := "?"
				if cmd.ProcessState != nil {
					code = fmt.Sprint(cmd.ProcessState.ExitCode())
				}
				return core.Error{Kind: core.Upstream, Detail: "git clone exited " + code + ": " + StripURLUserinfo(last)}
			}
			return nil
		case <-ticker.C:
			if !stalled && time.Since(time.Unix(0, output.activity.Load())) >= idle {
				stalled = true
				cancel()
			}
		}
	}
}
