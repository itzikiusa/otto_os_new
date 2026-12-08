package gitservice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"otto/internal/core"
	"otto/internal/gitcmd"
)

const StdoutCeiling = 128 * 1024 * 1024
const StderrCeiling = 1024 * 1024

type spawnClass uint8

const (
	localRead spawnClass = iota
	localWrite
	remote
	maintenance
)

type LocalGit struct {
	path      string
	options   Options
	lifecycle context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	closed    bool
	commands  sync.WaitGroup
}

func New(path string, options Options) *LocalGit {
	parent := options.Lifecycle
	if parent == nil {
		parent = context.Background()
	}
	life, cancel := context.WithCancel(parent)
	if options.GitBinary == "" {
		options.GitBinary = "git"
	}
	if options.LocalTimeout <= 0 {
		options.LocalTimeout = environmentSeconds("OTTO_GIT_TIMEOUT_SECS", 30)
	}
	if options.RemoteTimeout <= 0 {
		options.RemoteTimeout = environmentSeconds("OTTO_GIT_REMOTE_TIMEOUT_SECS", 180)
	}
	if options.StdoutLimit <= 0 || options.StdoutLimit > StdoutCeiling {
		options.StdoutLimit = StdoutCeiling
	}
	return &LocalGit{path: path, options: options, lifecycle: life, cancel: cancel}
}
func environmentSeconds(name string, fallback int) time.Duration {
	value, err := strconv.ParseUint(strings.TrimSpace(os.Getenv(name)), 10, 64)
	if err != nil || value == 0 || value > uint64((1<<63-1)/int64(time.Second)) {
		value = uint64(fallback)
	}
	return time.Duration(value) * time.Second
}
func (g *LocalGit) Path() string { return g.path }
func (g *LocalGit) Close() {
	g.mu.Lock()
	g.closed = true
	g.cancel()
	g.mu.Unlock()
	g.commands.Wait()
}
func (g *LocalGit) Run(ctx context.Context, args []string) (string, error) {
	out, err := g.run(ctx, args, nil, nil, localWrite)
	return lossyUTF8(out.stdout), err
}
func (g *LocalGit) RunRead(ctx context.Context, args []string) (string, error) {
	out, err := g.run(ctx, args, nil, nil, localRead)
	return lossyUTF8(out.stdout), err
}
func (g *LocalGit) RunRemote(ctx context.Context, args []string) (string, error) {
	out, err := g.run(ctx, args, nil, nil, remote)
	return lossyUTF8(out.stdout), err
}

type commandResult struct {
	stdout, stderr []byte
	code           int
	cut            bool
}

func (g *LocalGit) run(ctx context.Context, args []string, stdin []byte, environment []string, class spawnClass) (commandResult, error) {
	out, err := g.raw(ctx, args, stdin, environment, class)
	if err != nil {
		return out, err
	}
	if out.code != 0 {
		return out, classifyError(string(out.stderr), string(out.stdout), out.code)
	}
	return out, nil
}
func (g *LocalGit) raw(request context.Context, args []string, stdin []byte, environment []string, class spawnClass) (commandResult, error) {
	return g.capture(request, args, stdin, environment, class, g.options.StdoutLimit, false, nil)
}
func (g *LocalGit) capture(request context.Context, args []string, stdin []byte, environment []string, class spawnClass, limit int, truncate bool, stop func([]byte) bool) (commandResult, error) {
	return g.captureWithOptions(request, args, stdin, environment, class, limit, truncate, stop, 0, false)
}

func (g *LocalGit) captureWithOptions(request context.Context, args []string, stdin []byte, environment []string, class spawnClass, limit int, truncate bool, stop func([]byte) bool, timeoutOverride time.Duration, preserveTruncatedExit bool) (commandResult, error) {
	empty := commandResult{code: -1}
	info, err := os.Stat(g.path)
	if err != nil || !info.IsDir() {
		return empty, core.Error{Kind: core.NotFound, Detail: "repo path missing: " + g.path}
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return empty, core.Error{Kind: core.Upstream, Detail: "git service is shutting down"}
	}
	g.commands.Add(1)
	g.mu.Unlock()
	defer g.commands.Done()
	budget := g.options.LocalTimeout
	if class == remote {
		budget = g.options.RemoteTimeout
	}
	if timeoutOverride > 0 {
		budget = timeoutOverride
	}
	parent := g.lifecycle
	if class == localRead {
		parent = request
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if class == maintenance {
		ctx, cancel = context.WithCancel(parent)
	} else {
		ctx, cancel = context.WithTimeout(parent, budget)
	}
	defer cancel()
	lifecycleDone := make(chan struct{})
	stopLifecycle := context.AfterFunc(g.lifecycle, func() { defer close(lifecycleDone); cancel() })
	var lifecycleFence sync.Once
	finishLifecycle := func() {
		lifecycleFence.Do(func() {
			if !stopLifecycle() {
				<-lifecycleDone
			}
		})
	}
	defer finishLifecycle()
	argv := append(implicitConfig(args), args...)
	cmd := gitcmd.HardenedStdCommand(argv...)
	cmd.Path = g.options.GitBinary
	if !strings.ContainsRune(cmd.Path, os.PathSeparator) {
		resolved, lookupErr := exec.LookPath(cmd.Path)
		if lookupErr != nil {
			return empty, core.Error{Kind: core.Internal, Detail: "git io: " + lookupErr.Error()}
		}
		cmd.Path = resolved
	}
	cmd.Args[0] = g.options.GitBinary
	cmd.Dir = g.path
	cmd.Env = append(cmd.Env, g.options.Environment...)
	cmd.Env = append(cmd.Env, "LC_ALL=C")
	if hookVerb(verbOf(args)) && (g.options.PersonInitiated || !g.hooksPathInside(ctx)) {
		cmd.Env = append(cmd.Env, "GIT_CONFIG_PARAMETERS='core.fsmonitor=false'")
	}
	cmd.Env = append(cmd.Env, environment...)
	if class == localRead {
		cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	control := newGitStopControl(ctx)
	defer control.cancel()
	var exceeded atomic.Bool
	var stopped atomic.Bool
	stdout := &cappedOutput{limit: limit, overflow: func() {
		exceeded.Store(true)
		if class == localRead {
			control.request()
		}
	}}
	if stop != nil && class == localRead {
		stdout.stop = func(data []byte) {
			if !stopped.Load() && stop(data) {
				stopped.Store(true)
				control.request()
			}
		}
	}
	stderr := &cappedOutput{limit: StderrCeiling}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 2 * time.Second
	err = runGitOwned(cmd, control, func() bool {
		return control.force.Load() || class == localRead && ctx.Err() != context.DeadlineExceeded
	}, finishLifecycle)
	result := commandResult{stdout: stdout.Bytes(), stderr: stderr.Bytes(), code: 0}
	if cmd.ProcessState != nil {
		result.code = cmd.ProcessState.ExitCode()
	}
	if stopped.Load() {
		result.code = 0
		result.cut = true
		return result, nil
	}
	if exceeded.Load() && class == localRead && truncate {
		if !preserveTruncatedExit {
			result.code = 0
		}
		result.cut = true
		return result, nil
	}
	if exceeded.Load() && class == localRead {
		return result, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("git %s stdout exceeded %d bytes", verbOf(args), g.options.StdoutLimit)}
	}
	if ctx.Err() != nil {
		return result, core.Error{Kind: core.Upstream, Detail: "git " + verbOf(args) + " timed out or was cancelled: " + ctx.Err().Error()}
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return result, core.Error{Kind: core.Internal, Detail: "git io: " + err.Error()}
		}
	}
	return result, nil
}

type cappedOutput struct {
	buffer   bytes.Buffer
	limit    int
	overflow func()
	stop     func([]byte)
}

func (w *cappedOutput) Len() int       { return w.buffer.Len() }
func (w *cappedOutput) Bytes() []byte  { return w.buffer.Bytes() }
func (w *cappedOutput) String() string { return w.buffer.String() }

func (w *cappedOutput) Write(data []byte) (int, error) {
	n := len(data)
	left := w.limit - w.Len()
	if left > 0 {
		_, _ = w.buffer.Write(data[:min(left, n)])
	}
	if w.stop != nil {
		w.stop(w.buffer.Bytes())
	}
	if n > left && w.overflow != nil {
		w.overflow()
	}
	return n, nil
}

var _ io.Writer = (*cappedOutput)(nil)

func verbOf(args []string) string {
	takes := map[string]bool{"-c": true, "-C": true, "--git-dir": true, "--work-tree": true, "--namespace": true, "--super-prefix": true, "--config-env": true, "--exec-path": true, "--attr-source": true, "--list-cmds": true}
	for i := 0; i < len(args); i++ {
		if takes[args[i]] {
			i++
			continue
		}
		if !strings.HasPrefix(args[i], "-") {
			return args[i]
		}
	}
	return "command"
}
func hookVerb(verb string) bool {
	switch verb {
	case "commit", "merge", "pull", "push", "rebase", "cherry-pick", "revert", "am", "checkout", "switch":
		return true
	}
	return false
}
func implicitConfig(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	graph := strings.TrimSpace(os.Getenv("OTTO_GIT_COMMIT_GRAPH")) != "0"
	switch args[0] {
	case "fetch":
		if graph {
			return []string{"-c", "fetch.writeCommitGraph=true"}
		}
	case "pull":
		if graph {
			return []string{"-c", "merge.conflictStyle=diff3", "-c", "fetch.writeCommitGraph=true"}
		}
		fallthrough
	case "cherry-pick", "revert", "rebase", "merge", "am":
		return []string{"-c", "merge.conflictStyle=diff3"}
	case "stash":
		if len(args) > 1 && (args[1] == "pop" || args[1] == "apply") {
			return []string{"-c", "merge.conflictStyle=diff3"}
		}
	}
	return nil
}
func (g *LocalGit) hooksPathInside(ctx context.Context) bool {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return false
	}
	g.commands.Add(1)
	g.mu.Unlock()
	defer g.commands.Done()
	// Hardened config is temporarily relaxed only for non-executing config and
	// rev-parse probes. Their output never becomes shell input.
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	probeLifecycleDone := make(chan struct{})
	stopProbeLifecycle := context.AfterFunc(g.lifecycle, func() { defer close(probeLifecycleDone); cancel() })
	defer func() {
		if !stopProbeLifecycle() {
			<-probeLifecycleDone
		}
	}()
	probe := gitcmd.HardenedStdCommand("config", "--get", "core.hooksPath")
	probe.Path = g.options.GitBinary
	if !strings.ContainsRune(probe.Path, os.PathSeparator) {
		path, err := exec.LookPath(probe.Path)
		if err != nil {
			return false
		}
		probe.Path = path
	}
	probe.Dir = g.path
	probe.Env = append(probe.Env, g.options.Environment...)
	probe.Env = append(probe.Env, "GIT_CONFIG_PARAMETERS='core.fsmonitor=false'", "LC_ALL=C")
	var stdout cappedOutput
	stdout.limit = 64 * 1024
	probe.Stdout = &stdout
	probe.Stderr = &cappedOutput{limit: 4096}
	probe.WaitDelay = time.Second
	probeControl := newGitStopControl(probeCtx)
	defer probeControl.cancel()
	if err := runGitOwned(probe, probeControl, func() bool { return true }, func() {}); err != nil {
		return false
	}
	hooks := strings.TrimSpace(stdout.String())
	if hooks == "" {
		return false
	}
	top := g.path
	// g.path may be a subdirectory: source probes the actual repository root.
	topProbe := gitcmd.HardenedStdCommand("rev-parse", "--show-toplevel")
	topProbe.Path = probe.Path
	topProbe.Dir = g.path
	topProbe.Env = probe.Env
	var topOutput cappedOutput
	topOutput.limit = 64 * 1024
	topProbe.Stdout = &topOutput
	topProbe.Stderr = &cappedOutput{limit: 4096}
	topProbe.WaitDelay = time.Second
	topControl := newGitStopControl(probeCtx)
	defer topControl.cancel()
	if err := runGitOwned(topProbe, topControl, func() bool { return true }, func() {}); err != nil {
		return false
	}
	top = strings.TrimSpace(topOutput.String())
	return HooksPathInside(hooks, top)
}
func HooksPathInside(hooks, top string) bool {
	if top == "" {
		return false
	}
	if strings.HasPrefix(hooks, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		hooks = filepath.Join(home, hooks[2:])
	}
	canonical := func(path string) string {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			return real
		}
		return filepath.Clean(path)
	}
	top = canonical(top)
	if !filepath.IsAbs(hooks) {
		hooks = filepath.Join(top, hooks)
	}
	resolved := canonical(hooks)
	relative, err := filepath.Rel(top, resolved)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator))
}
