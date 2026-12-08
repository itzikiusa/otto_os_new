package browserlive

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type lifecycleStubbornChild struct {
	done  chan struct{}
	once  sync.Once
	kills atomic.Int32
	waits atomic.Int32
}

func (c *lifecycleStubbornChild) Done() <-chan struct{} { return c.done }
func (c *lifecycleStubbornChild) Kill() error           { c.kills.Add(1); return nil }
func (c *lifecycleStubbornChild) release()              { c.once.Do(func() { close(c.done) }) }
func (c *lifecycleStubbornChild) Wait(ctx context.Context) error {
	c.waits.Add(1)
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func lifecycleImmediateAfter(time.Duration) <-chan time.Time {
	timer := make(chan time.Time, 1)
	timer <- time.Now()
	return timer
}
func TestProcessLifecycleShutdownCannotCompleteBeforeOriginalChildReaped(t *testing.T) {
	rig := newProcessRig(t, false)
	child := &lifecycleStubbornChild{done: make(chan struct{})}
	spec := launchSourceSpec(Chrome, false)
	spec.UserDataDir = t.TempDir() + "/udd"
	process, e := StartChromeProcess(context.Background(), ProcessKey{Ephemeral: true}, spec, DownloadBlock, t.TempDir(), ProcessOptions{After: lifecycleImmediateAfter, Launch: func(context.Context, LaunchSpec) (*Launched, error) {
		return &Launched{Child: child, Conn: rig.conn, BrowserEvents: rig.events}, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		child.release()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := process.Shutdown(ctx); e != nil {
			t.Error(e)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e = process.Shutdown(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("unreaped original child must keep cleanup pending", e)
	}
	select {
	case <-process.shutdownDone:
		t.Fatal("shutdown completion closed while child is unreaped")
	default:
	}
	if child.kills.Load() != 1 {
		t.Fatal("original handle was not killed once", child.kills.Load())
	}
	child.release()
	retry, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if e = process.Shutdown(retry); e != nil {
		t.Fatal(e)
	}
	if child.waits.Load() == 0 {
		t.Fatal("retained original Wait was never joined")
	}
}

// Close initiates shutdown, but the transport goroutines remain deliberately
// inside Read/Write until release. This distinguishes closed from joined.
type lifecycleDelayedTransport struct {
	replies           chan []byte
	closing           chan struct{}
	release           chan struct{}
	once              sync.Once
	releaseOnce       sync.Once
	pending           []byte
	blockBrowserClose bool
	failSetup         bool
	closeEntered      chan struct{}
	closeOnce         sync.Once
	child             *lifecycleStubbornChild
}

func newLifecycleTransport(blockClose, failSetup bool) *lifecycleDelayedTransport {
	return &lifecycleDelayedTransport{replies: make(chan []byte, 8), closing: make(chan struct{}), release: make(chan struct{}), blockBrowserClose: blockClose, failSetup: failSetup, closeEntered: make(chan struct{}), child: &lifecycleStubbornChild{done: make(chan struct{})}}
}
func (t *lifecycleDelayedTransport) Read(buffer []byte) (int, error) {
	if len(t.pending) > 0 {
		n := copy(buffer, t.pending)
		t.pending = t.pending[n:]
		return n, nil
	}
	select {
	case frame := <-t.replies:
		t.pending = frame
		return t.Read(buffer)
	case <-t.closing:
		<-t.release
		return 0, io.EOF
	}
}
func (t *lifecycleDelayedTransport) Write(frame []byte) (int, error) {
	select {
	case <-t.closing:
		return 0, io.ErrClosedPipe
	default:
	}
	if len(frame) == 1 && frame[0] == 0 {
		return 1, nil
	}
	var command map[string]any
	if e := json.Unmarshal(frame, &command); e != nil {
		return 0, e
	}
	result := map[string]any{}
	method, _ := command["method"].(string)
	if method == "Browser.getVersion" {
		result["product"] = "Chrome/lifecycle-fixture"
	}
	reply := map[string]any{"id": command["id"], "result": result}
	if t.failSetup && method == "Browser.getVersion" {
		reply = map[string]any{"id": command["id"], "error": map[string]any{"code": -1, "message": "injected setup failure"}}
	}
	body, _ := json.Marshal(reply)
	t.replies <- append(body, 0)
	if method == "Browser.close" {
		t.closeOnce.Do(func() { close(t.closeEntered) })
		t.child.release()
		if t.blockBrowserClose {
			<-t.release
		}
	}
	return len(frame), nil
}
func (t *lifecycleDelayedTransport) Close() error { t.once.Do(func() { close(t.closing) }); return nil }
func (t *lifecycleDelayedTransport) unblock() {
	t.releaseOnce.Do(func() { close(t.release) })
	t.child.release()
}
func TestProcessLifecycleShutdownJoinsPipeWorkers(t *testing.T) {
	transport := newLifecycleTransport(true, false)
	conn, events := StartCDP(transport, transport)
	spec := launchSourceSpec(Chrome, false)
	spec.UserDataDir = t.TempDir() + "/udd"
	process, e := StartChromeProcess(context.Background(), ProcessKey{Ephemeral: true}, spec, DownloadBlock, t.TempDir(), ProcessOptions{Launch: func(context.Context, LaunchSpec) (*Launched, error) {
		return &Launched{Child: transport.child, Conn: conn, BrowserEvents: events}, nil
	}})
	if e != nil {
		transport.unblock()
		t.Fatal(e)
	}
	t.Cleanup(func() {
		transport.unblock()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := process.Shutdown(ctx); e != nil {
			t.Error(e)
		}
		if e := conn.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e = process.Shutdown(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("transport close must not masquerade as worker join", e)
	}
	select {
	case <-process.shutdownDone:
		t.Fatal("cleanup completed while pipe workers are blocked")
	default:
	}
	select {
	case <-transport.closing:
	default:
		t.Fatal("transport shutdown was not initiated")
	}
	select {
	case <-conn.joined:
		t.Fatal("controlled pipe workers unexpectedly joined")
	default:
	}
	transport.unblock()
	retry, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if e = process.Shutdown(retry); e != nil {
		t.Fatal(e)
	}
	select {
	case <-conn.joined:
	default:
		t.Fatal("pipe workers were not joined before success")
	}
}

type lifecycleCleanupLease interface {
	CleanupDone() <-chan struct{}
	WaitCleanup(context.Context) error
}

func TestProcessLifecycleSetupFailureRetainsCleanupLease(t *testing.T) {
	transport := newLifecycleTransport(false, true)
	conn, events := StartCDP(transport, transport)
	t.Cleanup(func() {
		transport.unblock()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := conn.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	spec := launchSourceSpec(Chrome, false)
	spec.UserDataDir = t.TempDir() + "/udd"
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, e := StartChromeProcess(ctx, ProcessKey{Ephemeral: true}, spec, DownloadBlock, t.TempDir(), ProcessOptions{Launch: func(context.Context, LaunchSpec) (*Launched, error) {
		return &Launched{Child: transport.child, Conn: conn, BrowserEvents: events}, nil
	}})
	if e == nil {
		t.Fatal("setup failure was accepted")
	}
	if time.Since(started) > 250*time.Millisecond {
		t.Fatal("failed setup ignored caller deadline", time.Since(started))
	}
	var owner lifecycleCleanupLease
	if !errors.As(e, &owner) {
		t.Fatal("setup error lost cleanup ownership", e)
	}
	var live *LiveError
	if !errors.As(e, &live) || live.Kind != LiveEngine {
		t.Fatal("setup error lost source classification", e)
	}
	wait, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if e = owner.WaitCleanup(wait); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("unreaped setup lease completed", e)
	}
	select {
	case <-owner.CleanupDone():
		t.Fatal("setup cleanup done closed early")
	default:
	}
	transport.unblock()
	retry, end := context.WithTimeout(context.Background(), time.Second)
	defer end()
	if e = owner.WaitCleanup(retry); e != nil {
		t.Fatal(e)
	}
	if transport.child.waits.Load() == 0 {
		t.Fatal("setup cleanup never joined original child")
	}
	select {
	case <-conn.joined:
	default:
		t.Fatal("setup transport was not joined")
	}
}

type lifecycleLeaseError struct{ done chan struct{} }

func (e *lifecycleLeaseError) Error() string                { return "controlled failed setup cleanup" }
func (e *lifecycleLeaseError) CleanupDone() <-chan struct{} { return e.done }
func (e *lifecycleLeaseError) WaitCleanup(ctx context.Context) error {
	select {
	case <-e.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func TestProcessLifecycleRuntimeRetainsFailedSetupOwner(t *testing.T) {
	lease := &lifecycleLeaseError{done: make(chan struct{})}
	var release sync.Once
	runtime := runtimeFixture(t, func(options *RuntimeOptions) {
		binary := options.DataDir + "/browser"
		if e := os.WriteFile(binary, []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
		options.LookupEnv = func(key string) (string, bool) {
			if key == ChromeBinaryEnvironment {
				return binary, true
			}
			return "", false
		}
		options.StartProxy = func(ctx context.Context) (*GuardProxy, error) {
			return StartGuardProxyWithIO(ctx, nil, &runtimeListener{done: make(chan struct{})}, nil)
		}
		options.StartProcess = func(context.Context, ProcessKey, LaunchSpec, DownloadPolicy, string, ProcessOptions) (*ChromeProcess, error) {
			return nil, lease
		}
	})
	t.Cleanup(func() { release.Do(func() { close(lease.done) }) })
	_, _, e := runtime.Open(context.Background(), fixtureOpenParams())
	if !errors.Is(e, lease) {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e = runtime.Shutdown(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("runtime discarded failed-setup owner", e)
	}
	release.Do(func() { close(lease.done) })
	retry, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if e = runtime.Shutdown(retry); e != nil {
		t.Fatal(e)
	}
}

func TestProcessLifecycleUnexpectedExitUsesOneRetainedCleanupOwner(t *testing.T) {
	rig := newProcessRig(t, false)
	child := &lifecycleStubbornChild{done: make(chan struct{})}
	spec := launchSourceSpec(Chrome, false)
	spec.UserDataDir = t.TempDir() + "/udd"
	process, e := StartChromeProcess(context.Background(), ProcessKey{Ephemeral: true}, spec, DownloadBlock, t.TempDir(), ProcessOptions{After: lifecycleImmediateAfter, Launch: func(context.Context, LaunchSpec) (*Launched, error) {
		return &Launched{Child: child, Conn: rig.conn, BrowserEvents: rig.events}, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		child.release()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := process.Shutdown(ctx); e != nil {
			t.Error(e)
		}
	})
	process.Conn.Shutdown()
	deadline := time.Now().Add(time.Second)
	for child.kills.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("unexpected exit did not start retained cleanup")
		}
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e = process.Shutdown(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("unreaped spontaneous exit falsely completed", e)
	}
	if child.kills.Load() != 1 {
		t.Fatal("exit and explicit shutdown created duplicate cleanup actors", child.kills.Load())
	}
	child.release()
	retry, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if e = process.Shutdown(retry); e != nil {
		t.Fatal(e)
	}
	select {
	case <-process.Conn.joined:
	default:
		t.Fatal("spontaneous exit did not join pipe")
	}
}
