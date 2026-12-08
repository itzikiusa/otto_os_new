//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	terminal "github.com/creack/pty"
	"golang.org/x/sys/unix"
	"otto/internal/core"
)

const KillGrace = 2 * time.Second

var ErrUnsupportedRuntime = errors.New("PTY runtime requires the Unix waitid(WNOWAIT) observer (CGO enabled)")
var nextSpawn atomic.Uint64

// CommandSpec mirrors the source protocol, including environment pairs rather
// than an object, so duplicate overrides retain their ordered meaning.
// KillTimer is the owned wait between native shutdown signals. A process may
// supply a timer source without changing the source KillGrace budget.
type KillTimer interface {
	C() <-chan time.Time
	Stop() bool
}
type nativeKillTimer struct{ timer *time.Timer }

func (t nativeKillTimer) C() <-chan time.Time { return t.timer.C }
func (t nativeKillTimer) Stop() bool          { return t.timer.Stop() }

type CommandSpec struct {
	Program string      `json:"program"`
	Args    []string    `json:"args"`
	CWD     *string     `json:"cwd"`
	Env     [][2]string `json:"env"`
	// KillTimerSource applies only to a directly owned local process. It is not
	// serialized to a holder/remote peer; nil retains real monotonic timers.
	KillTimerSource func(time.Duration) KillTimer `json:"-"`
	// NowSource stamps local output and uptime on the same instance clock.
	NowSource func() time.Time `json:"-"`
}
type Handle struct{ state *processState }
type processState struct {
	killTimerSource func(time.Duration) KillTimer
	master          *os.File
	cmd             *exec.Cmd
	pid             int
	seq             uint64
	mu              sync.Mutex
	exited          bool
	observed        chan struct{}
	waited          chan struct{}
	code            int
	masterMu        sync.Mutex
	mirror          *mirror
	readerDone      chan struct{}
	input           *inputQueue
	closeOnce       sync.Once
	held            *heldConn
	holderDone      <-chan struct{} // exact original exec.Cmd.Wait, nil for adopted holders
	exitOnce        sync.Once
	readerOnce      sync.Once
}

func Spawn(spec CommandSpec) (*Handle, error) { return SpawnSized(spec, DefaultCols, DefaultRows) }
func SpawnSized(spec CommandSpec, cols, rows uint16) (*Handle, error) {
	return spawnLocal(spec, cols, rows, NewRing(DefaultMaxLines, DefaultMaxBytes))
}
func spawnLocal(spec CommandSpec, cols, rows uint16, ring *RingBuffer) (*Handle, error) {
	if err := runtimeSupported(); err != nil {
		return nil, err
	}
	if err := ValidateResize(cols, rows); err != nil {
		cols, rows = DefaultCols, DefaultRows
	}
	master, slave, err := terminal.Open()
	if err != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "openpty: " + err.Error()}
	}
	if err = terminal.Setsize(master, &terminal.Winsize{Cols: cols, Rows: rows}); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, core.Error{Kind: core.Internal, Detail: "openpty: " + err.Error()}
	}
	cmd, err := prepareCommand(spec)
	if err == nil {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
		err = cmd.Start()
	}
	_ = slave.Close()
	if err != nil {
		_ = master.Close()
		return nil, core.Error{Kind: core.Internal, Detail: "spawn " + spec.Program + ": " + err.Error()}
	}
	// A pollable nonblocking duplicate lets Close unblock both reader and writer.
	// NewFile sees O_NONBLOCK, so Fd used for ioctls does not undo pollability.
	pollable, err := pollableMaster(master)
	if err != nil {
		_ = unix.Kill(-cmd.Process.Pid, unix.SIGKILL)
		_ = cmd.Process.Kill()
		_ = master.Close()
		_ = cmd.Wait()
		return nil, core.Error{Kind: core.Internal, Detail: "pty master: " + err.Error()}
	}
	s := &processState{killTimerSource: spec.KillTimerSource, master: pollable, cmd: cmd, pid: cmd.Process.Pid, seq: nextSpawn.Add(1), observed: make(chan struct{}), waited: make(chan struct{}), mirror: newMirrorWithClock(cols, rows, ring, spec.NowSource), readerDone: make(chan struct{})}
	s.input = newInputQueue(pollable, s.mirror.echo)
	go s.readOutput()
	go s.waitChild()
	return &Handle{state: s}, nil
}

// portable-pty resolves executables against the final child PATH, relative to
// the selected child CWD. os/exec.Command's parent-PATH lookup differs.
func prepareCommand(spec CommandSpec) (*exec.Cmd, error) {
	env := commandEnvironment(spec.Env)
	lookup := make(map[string]string, len(env))
	for _, pair := range env {
		key, value, _ := strings.Cut(pair, "=")
		lookup[key] = value
	}
	home, ok := lookup["HOME"]
	if !ok {
		home = "/"
		if account, err := user.Current(); err == nil {
			home = account.HomeDir
		}
	}
	dir := home
	if spec.CWD != nil {
		if info, err := os.Stat(*spec.CWD); err == nil && info.IsDir() {
			dir = *spec.CWD
		}
	}
	if dir == "" {
		return nil, &os.PathError{Op: "chdir", Path: dir, Err: syscall.ENOENT}
	}
	// Make executable candidates absolute before exec.Cmd applies its child Dir.
	if !filepath.IsAbs(dir) {
		parent, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		dir = joinOSPath(parent, dir)
	}
	program, err := resolveProgram(spec.Program, dir, lookup)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(program, spec.Args...)
	cmd.Args[0] = spec.Program
	cmd.Dir = dir
	cmd.Env = env
	return cmd, nil
}

// Keep symlinks and dot components for kernel resolution. filepath.Join/Abs
// would erase `link/..` before the OS can interpret the symlink target.
func joinOSPath(base, child string) string {
	if filepath.IsAbs(child) {
		return child
	}
	if base == "" {
		return child
	}
	return base + string(os.PathSeparator) + child
}
func resolveProgram(program, dir string, env map[string]string) (string, error) {
	isDirectory := func(candidate string) bool { info, err := os.Stat(candidate); return err == nil && info.IsDir() }
	if filepath.IsAbs(program) {
		if isDirectory(program) {
			return "", fmt.Errorf("Unable to spawn %s because it is a directory", program)
		}
		if err := unix.Access(program, unix.X_OK); err != nil {
			if unix.Access(program, unix.F_OK) == nil {
				return "", fmt.Errorf("Unable to spawn %s because it is not executable (%v)", program, err)
			}
			return "", fmt.Errorf("Unable to spawn %s because it doesn't exist on the filesystem (%v)", program, err)
		}
		return program, nil
	}
	if program == "." || program == ".." || strings.HasPrefix(program, "./") || strings.HasPrefix(program, "../") {
		candidate := joinOSPath(dir, program)
		if isDirectory(candidate) {
			return "", fmt.Errorf("Unable to spawn %s because it is a directory", candidate)
		}
		if unix.Access(candidate, unix.X_OK) == nil {
			return candidate, nil
		}
		if unix.Access(candidate, unix.F_OK) == nil {
			return "", fmt.Errorf("Unable to spawn %s because it is not executable", candidate)
		}
		return "", fmt.Errorf("Unable to spawn %s because it does not exist", candidate)
	}
	path, ok := env["PATH"]
	diagnostics := []string{}
	if ok {
		for _, entry := range strings.Split(path, ":") {
			base := entry
			if !filepath.IsAbs(base) {
				base = joinOSPath(dir, base)
			}
			candidate := joinOSPath(base, program)
			if isDirectory(candidate) {
				diagnostics = append(diagnostics, candidate+" exists but is a directory")
			} else if unix.Access(candidate, unix.X_OK) == nil {
				return candidate, nil
			} else if unix.Access(candidate, unix.F_OK) == nil {
				diagnostics = append(diagnostics, candidate+" exists but is not executable")
			}
		}
		diagnostics = append(diagnostics, fmt.Sprintf("No viable candidates found in PATH %q", path))
	} else {
		diagnostics = append(diagnostics, "Unable to resolve the PATH")
	}
	return "", fmt.Errorf("Unable to spawn %s because:\n%s", program, strings.Join(diagnostics, ".\n"))
}
func commandEnvironment(overrides [][2]string) []string {
	env := make(map[string]string)
	order := []string{}
	set := func(key, value string) {
		if _, ok := env[key]; !ok {
			order = append(order, key)
		}
		env[key] = value
	}
	for _, pair := range os.Environ() {
		if key, value, ok := strings.Cut(pair, "="); ok && key != "OTTO_PTY_HOLDER" {
			set(key, value)
		}
	}
	if _, exists := env["SHELL"]; !exists {
		set("SHELL", accountShell())
	}
	supplied := make(map[string]bool)
	for _, pair := range overrides {
		supplied[pair[0]] = true
	}
	for _, pair := range [][2]string{{"TERM", "xterm-256color"}, {"COLORTERM", "truecolor"}, {"LANG", "en_US.UTF-8"}} {
		if _, ok := env[pair[0]]; !ok && !supplied[pair[0]] {
			set(pair[0], pair[1])
		}
	}
	for _, pair := range overrides {
		set(pair[0], pair[1])
	}
	result := make([]string, 0, len(order))
	for _, key := range order {
		result = append(result, key+"="+env[key])
	}
	return result
}
func pollableMaster(master *os.File) (*os.File, error) {
	raw, err := master.SyscallConn()
	if err != nil {
		return nil, err
	}
	fd := -1
	var inner error
	err = raw.Control(func(original uintptr) {
		fd, inner = unix.FcntlInt(original, unix.F_DUPFD_CLOEXEC, 0)
		if inner == nil {
			inner = unix.SetNonblock(fd, true)
		}
	})
	if err != nil || inner != nil {
		if fd >= 0 {
			_ = unix.Close(fd)
		}
		if err != nil {
			return nil, err
		}
		return nil, inner
	}
	file := os.NewFile(uintptr(fd), master.Name())
	_ = master.Close()
	return file, nil
}
func (s *processState) readOutput() {
	defer s.finishOutput()
	buf := make([]byte, 64*1024)
	for {
		n, err := s.master.Read(buf)
		if n > 0 {
			for start := 0; start < n; start += 8192 {
				data := append([]byte(nil), buf[start:min(start+8192, n)]...)
				s.mirror.feedOwned(data)
			}
		}
		if err != nil || n == 0 {
			return
		}
	}
}
func (s *processState) waitChild() {
	// Mark under the signal mutex BEFORE reaping: no later group signal may
	// target a PID which the OS has already made available for reuse.
	_ = waitUnreaped(s.pid)
	s.mu.Lock()
	s.exited = true
	close(s.observed)
	s.mu.Unlock()
	err := s.cmd.Wait()
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
			if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				code = 1
			}
		} else {
			code = -1
		}
	}
	s.code = code
	close(s.waited)
}
func (h *Handle) PID() int         { return h.state.pid }
func (h *Handle) SpawnSeq() uint64 { return h.state.seq }
func (h *Handle) HasExited() bool  { s := h.state; s.mu.Lock(); defer s.mu.Unlock(); return s.exited }
func (h *Handle) Wait(ctx context.Context) (int, error) {
	select {
	case <-h.state.waited:
		return h.state.code, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}
func (h *Handle) Uptime() time.Duration { return h.state.mirror.now().Sub(h.state.mirror.epoch) }

// OutputRevision counts actual bytes, excluding restored snapshots and idle age.
func (h *Handle) OutputRevision() uint64 { return h.state.mirror.outputRevision.Load() }
func (h *Handle) LastOutputAt() time.Time {
	return h.state.mirror.epoch.Add(time.Duration(h.state.mirror.lastMS.Load()) * time.Millisecond)
}

// LastOutputAge uses the same instance clock as Uptime and output stamps.
// The default clock is real monotonic time; injected local clocks never mix
// their output timestamps with the process wall clock.
func (h *Handle) LastOutputAge() time.Duration {
	return h.state.mirror.now().Sub(h.LastOutputAt())
}
func (h *Handle) OutputClosed() <-chan struct{}  { return h.state.readerDone }
func (h *Handle) Subscribe() *OutputSubscription { return h.state.mirror.output.subscribe() }
func (h *Handle) Scrollback(lines int) []byte {
	m := h.state.mirror
	m.ringMu.Lock()
	defer m.ringMu.Unlock()
	return m.ring.Tail(lines)
}
func (h *Handle) Search(query string, limit int) []SearchHit {
	m := h.state.mirror
	m.ringMu.Lock()
	snapshot := m.ring.Lines()
	m.ringMu.Unlock()
	return SearchLines(snapshot, query, limit)
}
func (h *Handle) EchoStats() EchoStats    { return h.state.mirror.echo.stats() }
func (h *Handle) Write(data []byte) error { return h.state.input.write(data) }
func (h *Handle) WriteAsync(ctx context.Context, data []byte, timeout time.Duration) error {
	return h.state.input.writeAsync(ctx, data, timeout, nil)
}
func (h *Handle) WriteAsyncAuthorized(ctx context.Context, data []byte, timeout time.Duration, auth *InputAuthorization) error {
	return h.state.input.writeAsync(ctx, data, timeout, auth)
}
func (h *Handle) Size() (uint16, uint16) { return h.state.mirror.size() }
func (h *Handle) Resize(cols, rows uint16) error {
	s := h.state
	return s.mirror.resize(cols, rows, func() error {
		if s.held != nil {
			if err := s.held.resize(cols, rows); err != nil {
				return core.Error{Kind: core.Internal, Detail: "pty resize (holder): " + err.Error()}
			}
			return nil
		}
		s.masterMu.Lock()
		defer s.masterMu.Unlock()
		if err := terminal.Setsize(s.master, &terminal.Winsize{Cols: cols, Rows: rows}); err != nil {
			return core.Error{Kind: core.Internal, Detail: "pty resize: " + err.Error()}
		}
		return nil
	})
}
func (h *Handle) Capture() ScreenCapture { return h.state.mirror.capture() }
func (h *Handle) CaptureAndSubscribe() (ScreenCapture, *OutputSubscription) {
	return h.state.mirror.captureAndSubscribe()
}
func (h *Handle) SnapshotAndSubscribe(lines int) OutputSnapshot {
	return h.state.mirror.snapshotAndSubscribe(lines)
}
func (h *Handle) ScreenSnapshot() []byte               { return h.Capture().Format(0) }
func (h *Handle) SnapshotWithHistory(lines int) []byte { return h.Capture().Format(lines) }
func (h *Handle) ScreenRows() []string                 { return h.state.mirror.screenRows() }
func (h *Handle) ScreenSize() (uint16, uint16)         { cols, rows := h.Size(); return rows, cols }
func (h *Handle) SetHistoryCap(lines int) {
	h.state.mirror.setHistoryCap(lines)
	if h.state.held != nil {
		h.state.held.setHistoryCap(min(max(lines, 1), EmulatorScrollbackLines))
	}
}
func (h *Handle) EmulatorStats() EmulatorStats { return h.state.mirror.stats() }
func (s *processState) signal(foreground int, signal unix.Signal) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exited {
		return false
	}
	if err := unix.Kill(-s.pid, signal); err != nil {
		_ = unix.Kill(s.pid, signal)
	}
	if foreground > 0 && foreground != s.pid {
		_ = unix.Kill(-foreground, signal)
	}
	return true
}
func (h *Handle) Kill() error {
	s := h.state
	if s.held != nil {
		if h.HasExited() {
			return nil
		}
		return s.held.kill()
	}
	if h.HasExited() {
		return nil
	}
	foreground := 0
	if raw, err := s.master.SyscallConn(); err == nil {
		_ = raw.Control(func(fd uintptr) { foreground, _ = unix.IoctlGetInt(int(fd), unix.TIOCGPGRP) })
	}
	if !s.signal(foreground, unix.SIGHUP) {
		return nil
	}
	go func() {
		for _, sig := range []unix.Signal{unix.SIGTERM, unix.SIGKILL} {
			var timer KillTimer
			if s.killTimerSource != nil {
				timer = s.killTimerSource(KillGrace)
			} else {
				timer = nativeKillTimer{time.NewTimer(KillGrace)}
			}
			select {
			case <-s.observed:
				timer.Stop()
				return
			case <-timer.C():
			}
			if !s.signal(foreground, sig) {
				return
			}
		}
	}()
	return nil
}
func (h *Handle) Close() error {
	s := h.state
	var result error
	s.closeOnce.Do(func() {
		if s.held != nil {
			if !s.held.detached.Load() && !detachAllHolders.Load() {
				_ = h.Kill()
				s.held.release()
			}
			s.held.close()
		} else {
			_ = h.Kill()
			s.masterMu.Lock()
			result = s.master.Close()
			s.masterMu.Unlock()
		}
		s.input.close()
		s.mirror.output.close()
	})
	return result
}
func (s *processState) finishOutput() { s.readerOnce.Do(func() { close(s.readerDone) }) }
func (s *processState) heldExited(code int) {
	s.exitOnce.Do(func() {
		s.mu.Lock()
		s.exited = true
		close(s.observed)
		s.mu.Unlock()
		s.code = code
		s.finishOutput()
		close(s.waited)
	})
}
func (h *Handle) Holder() *HolderInfo {
	if h.state.held == nil {
		return nil
	}
	info := h.state.held.info
	info.Meta = append([]byte(nil), info.Meta...)
	if info.ChildPID != nil {
		pid := *info.ChildPID
		info.ChildPID = &pid
	}
	if info.Exited != nil {
		code := *info.Exited
		info.Exited = &code
	}
	return &info
}
func (h *Handle) HolderSocket() string {
	if h.state.held == nil {
		return ""
	}
	return h.state.held.path
}
func (h *Handle) Detach() {
	if h.state.held != nil {
		h.state.held.detached.Store(true)
	}
}
