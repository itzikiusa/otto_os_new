//go:build darwin || linux

package pty

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"otto/internal/core"
)

const holderHandshakeTimeout = 5 * time.Second
const holderLaunchTimeout = 10 * time.Second
const holderClientDrain = 500 * time.Millisecond
const holderTerminateConfirm = 2*KillGrace + time.Second
const DefaultHolderOrphanTTL = 24 * time.Hour
const DefaultHolderExitLinger = 10 * time.Minute

var detachAllHolders atomic.Bool

func DetachAllOnClose() { detachAllHolders.Store(true) }

type HolderLauncher struct {
	Program string
	Args    []string
}
type HolderConfig struct {
	Dir                   string
	Launcher              HolderLauncher
	OrphanTTL, ExitLinger time.Duration
}

func NewHolderConfig(dir string, launcher HolderLauncher) HolderConfig {
	return HolderConfig{Dir: dir, Launcher: launcher, OrphanTTL: DefaultHolderOrphanTTL, ExitLinger: DefaultHolderExitLinger}
}
func HolderConfigForDataDir(dataDir string, launcher HolderLauncher) *HolderConfig {
	dir := joinOSPath(dataDir, "pty-holders")
	if len(dir)+22 > 100 {
		hash := fnv.New32a()
		_, _ = hash.Write([]byte(dataDir))
		dir = joinOSPath(os.TempDir(), fmt.Sprintf("otto-ptyh-%08x", hash.Sum32()))
	}
	if len(dir)+22 > 100 {
		return nil
	}
	config := NewHolderConfig(dir, launcher)
	return &config
}
func (c HolderConfig) EnsureDir() error {
	if err := os.MkdirAll(c.Dir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(c.Dir, 0700); err != nil {
		return err
	}
	info, err := os.Stat(c.Dir)
	if err != nil {
		return err
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || int(stat.Uid) != os.Geteuid() {
		return fmt.Errorf("%s is not owned by this user", c.Dir)
	}
	return nil
}
func (c HolderConfig) NewSocketPath() string {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		panic("PTY holder socket randomness unavailable: " + err.Error())
	}
	return joinOSPath(c.Dir, hex.EncodeToString(random[:])+".sock")
}
func (c HolderConfig) Sockets() []string {
	entries, err := os.ReadDir(c.Dir)
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".sock" {
			out = append(out, joinOSPath(c.Dir, entry.Name()))
		}
	}
	return out
}
func SpawnHeld(config HolderConfig, spec CommandSpec, cols, rows uint16, meta json.RawMessage) (*Handle, error) {
	if err := runtimeSupported(); err != nil {
		return nil, err
	}
	if err := config.EnsureDir(); err != nil {
		return nil, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("pty holder dir %s: %v", config.Dir, err)}
	}
	socket := config.NewSocketPath()
	orphan, linger := uint64(max(0, config.OrphanTTL)/time.Second), uint64(max(0, config.ExitLinger)/time.Second)
	if meta == nil {
		meta = json.RawMessage("null")
	}
	request := HolderSpawn{Socket: socket, Command: spec, Cols: cols, Rows: rows, Meta: meta, OrphanTTLSecs: &orphan, ExitLingerSecs: &linger}
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "pty holder request: " + err.Error()}
	}
	cmd := exec.Command(config.Launcher.Program, config.Launcher.Args...)
	cmd.Env = append(os.Environ(), HolderEnv+"=1")
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("start pty holder %s: %v", config.Launcher.Program, err)}
	}
	if _, err = stdin.Write(payload); err != nil {
		stdin.Close()
		_ = cmd.Process.Kill()
		stdout.Close()
		_ = cmd.Wait()
		return nil, core.Error{Kind: core.Internal, Detail: "pty holder request: " + err.Error()}
	}
	stdin.Close()
	verdict := make(chan error, 1)
	holderDone := make(chan struct{})
	go func() {
		defer close(holderDone)
		reader := bufio.NewReader(stdout)
		var result error = errors.New("pty holder exited before it was ready")
		for {
			line, err := reader.ReadString('\n')
			if strings.Contains(line, HolderReadyPrefix) {
				result = nil
				break
			}
			if at := strings.Index(line, HolderErrorPrefix); at >= 0 {
				result = errors.New(strings.TrimSpace(line[at+len(HolderErrorPrefix):]))
				break
			}
			if err != nil {
				break
			}
		}
		verdict <- result
		stdout.Close()
		_ = cmd.Wait()
	}()
	timer := time.NewTimer(holderLaunchTimeout)
	defer timer.Stop()
	select {
	case err := <-verdict:
		if err != nil {
			_ = TerminateHolder(socket)
			_ = waitHolderGone(socket, holderTerminateConfirm)
			joinFailedHolderWait(holderDone, cmd.Process.Kill, stdout.Close)
			return nil, core.Error{Kind: core.Internal, Detail: "pty holder: " + err.Error()}
		}
	case <-timer.C:
		if TerminateHolder(socket) == nil {
			_ = waitHolderGone(socket, holderTerminateConfirm)
		}
		joinFailedHolderWait(holderDone, cmd.Process.Kill, stdout.Close)
		_ = os.Remove(socket)
		return nil, core.Error{Kind: core.Internal, Detail: "pty holder did not start within 10s"}
	}
	handle, err := Adopt(socket)
	if err != nil {
		_ = TerminateHolder(socket)
		_ = waitHolderGone(socket, holderTerminateConfirm)
		joinFailedHolderWait(holderDone, cmd.Process.Kill, stdout.Close)
		return nil, core.Error{Kind: core.Internal, Detail: "attach to new pty holder: " + err.Error()}
	}
	handle.state.holderDone = holderDone
	return handle, nil
}

type AdoptErrorKind uint8

const (
	AdoptStale AdoptErrorKind = iota
	AdoptIncompatible
	AdoptFailed
)

type AdoptError struct {
	Kind   AdoptErrorKind
	Info   *HolderInfo
	Detail string
}

func (e *AdoptError) Error() string {
	switch e.Kind {
	case AdoptStale:
		return "pty holder is gone (stale socket)"
	case AdoptIncompatible:
		return fmt.Sprintf("pty holder speaks protocol %d.%d (%s), this build %d.%d", e.Info.ProtoMajor, e.Info.ProtoMinor, e.Info.HolderVersion, HolderProtoMajor, HolderProtoMinor)
	default:
		return e.Detail
	}
}
func holderGone(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, os.ErrNotExist)
}
func waitHolderGone(socket string, within time.Duration) error {
	deadline := time.Now().Add(within)
	for {
		conn, err := net.DialTimeout("unix", socket, holderHandshakeTimeout)
		if holderGone(err) {
			return nil
		}
		if conn != nil {
			conn.Close()
		}
		if !time.Now().Before(deadline) {
			return errors.New("pty holder still running after terminate")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
func TerminateHolder(socket string) error {
	conn, err := net.DialTimeout("unix", socket, holderHandshakeTimeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(holderHandshakeTimeout))
	if err := writeFrame(conn, frameHello, ourHello()); err != nil {
		return err
	}
	kind, _, err := readFrame(conn)
	if err != nil {
		return err
	}
	if kind != frameHelloAck {
		return fmt.Errorf("pty holder: unexpected frame %#x instead of HELLO_ACK", kind)
	}
	if err := writeFrame(conn, frameKill, nil); err != nil {
		return err
	}
	if err := writeFrame(conn, frameRelease, nil); err != nil {
		return err
	}
	deadline := time.Now().Add(300 * time.Millisecond)
	var sink [4096]byte
	for time.Now().Before(deadline) {
		conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		if _, err := conn.Read(sink[:]); errors.Is(err, io.EOF) {
			break
		}
	}
	return nil
}

// Only the explicit helper entry point may call this; normal daemon boot never
// interprets the environment marker as a request to open a PTY.
func RunHolderFromStdin() int {
	if _, ok := os.LookupEnv(HolderEnv); !ok {
		fmt.Fprintln(os.Stderr, "pty-holder: internal command, started by the Otto daemon")
		return 2
	}
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprint(os.Stdout, holderFailureLine("read request: "+err.Error()))
		return 1
	}
	var request HolderSpawn
	if err := json.Unmarshal(raw, &request); err != nil {
		fmt.Fprint(os.Stdout, holderFailureLine("parse request: "+err.Error()))
		return 1
	}
	return runHolder(request)
}
func runHolder(request HolderSpawn) int {
	unix.Umask(0077)
	if _, err := os.Stat(request.Socket); err == nil {
		_ = os.Remove(request.Socket)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: request.Socket, Net: "unix"})
	if err != nil {
		fmt.Fprint(os.Stdout, holderFailureLine(fmt.Sprintf("bind %s: %v", request.Socket, err)))
		return 1
	}
	defer listener.Close()
	_ = os.Chmod(request.Socket, 0600)
	handle, err := spawnLocal(request.Command, request.Cols, request.Rows, NewRing(0, 0))
	if err != nil {
		listener.Close()
		_ = os.Remove(request.Socket)
		fmt.Fprint(os.Stdout, holderFailureLine(err.Error()))
		return 1
	}
	defer handle.Close()
	ready, _ := json.Marshal(map[string]any{"holder_pid": os.Getpid(), "child_pid": handle.PID()})
	fmt.Fprintf(os.Stdout, "%s%s\n", HolderReadyPrefix, ready)
	if file, err := os.OpenFile(os.DevNull, os.O_RDWR, 0); err == nil {
		fd := int(file.Fd())
		for _, target := range []int{0, 1, 2} {
			_ = unix.Dup2(fd, target)
		}
		if fd > 2 {
			file.Close()
		}
	}
	shared := newHolderServer(handle, request)
	shared.serve(listener)
	_ = os.Remove(request.Socket)
	return 0
}

// An unbounded channel matches source Tokio unbounded queues without dropping
// acknowledgements or accepted input. Cancellation never retracts PTY jobs.
type holderQueue[T any] struct {
	mu      sync.Mutex
	items   []T
	changed chan struct{}
	closed  bool
}

func newHolderQueue[T any]() *holderQueue[T] { return &holderQueue[T]{changed: make(chan struct{})} }
func (q *holderQueue[T]) signal()            { close(q.changed); q.changed = make(chan struct{}) }
func (q *holderQueue[T]) push(item T) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	q.items = append(q.items, item)
	q.signal()
	return true
}
func (q *holderQueue[T]) tryPop() (T, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var zero T
	if len(q.items) == 0 {
		return zero, false
	}
	item := q.items[0]
	q.items[0] = zero
	q.items = q.items[1:]
	return item, true
}

var holderReady = func() <-chan struct{} { c := make(chan struct{}); close(c); return c }()

func (q *holderQueue[T]) ready() <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) > 0 {
		return holderReady
	}
	if q.closed {
		return nil
	}
	return q.changed
}
func (q *holderQueue[T]) pop(ctx context.Context) (T, bool) {
	for {
		q.mu.Lock()
		var zero T
		if ctx.Err() != nil {
			q.mu.Unlock()
			return zero, false
		}
		if len(q.items) > 0 {
			item := q.items[0]
			q.items[0] = zero
			q.items = q.items[1:]
			q.mu.Unlock()
			return item, true
		}
		if q.closed {
			q.mu.Unlock()
			return zero, false
		}
		// Empty check and wait-channel capture must be one critical section.
		// Otherwise a push between them leaves us waiting on the next generation.
		changed := q.changed
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return zero, false
		case <-changed:
		}
	}
}
func (q *holderQueue[T]) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.closed {
		q.closed = true
		q.signal()
	}
}
