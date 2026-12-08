package ownedchild

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The child is the current test binary, using the actual control framing.
// It exits by returning from the selected test, never os.Exit or a fake PID.
func TestOwnedQuitHelperProcess(t *testing.T) {
	if os.Getenv("OTTO_OWNED_QUIT_HELPER") != "1" {
		return
	}
	if _, e := ReadStart(os.Stdin); e != nil {
		t.Fatal(e)
	}
	if e := WriteReady(os.Stdout, Ready{Version: 1, Address: "127.0.0.1:42001"}); e != nil {
		t.Fatal(e)
	}
	if _, e := io.Copy(io.Discard, os.Stdin); e != nil {
		t.Fatal(e)
	}
	if gate := os.Getenv("OTTO_OWNED_QUIT_GATE"); gate != "" {
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			if _, e := os.Stat(gate); e == nil {
				break
			}
			select {
			case <-tick.C:
			case <-deadline.C:
				t.Fatal("owned test never released original child exit")
			}
		}
	}
	if os.Getenv("OTTO_OWNED_QUIT_FAILURE") == "1" {
		t.Error("original owned child failed after receiving shutdown")
	}
}

type quitProcessControl struct {
	reader io.ReadCloser
	writer io.WriteCloser
	once   sync.Once
	err    error
}

func (c *quitProcessControl) Read(p []byte) (int, error)  { return c.reader.Read(p) }
func (c *quitProcessControl) Write(p []byte) (int, error) { return c.writer.Write(p) }
func (c *quitProcessControl) Close() error {
	c.once.Do(func() { c.err = c.writer.Close() })
	return c.err
}

type quitProcessChild struct {
	cmd     *exec.Cmd
	control *quitProcessControl
	waits   atomic.Int32
	joined  atomic.Bool
}

func (c *quitProcessChild) Control() io.ReadWriteCloser { return c.control }
func (c *quitProcessChild) Wait() error {
	c.waits.Add(1)
	e := c.cmd.Wait()
	_ = c.control.reader.Close()
	c.joined.Store(true)
	return e
}

type quitShellObservation struct {
	owner Lifetime
	ctx   context.Context
}

func quitProcessFixture(t *testing.T, gate string, fail bool) (*quitProcessChild, quitShellObservation, <-chan struct{}) {
	t.Helper()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestOwnedQuitHelperProcess$")
	cmd.Env = append(os.Environ(), "OTTO_OWNED_QUIT_HELPER=1", "OTTO_OWNED_QUIT_GATE="+gate)
	if fail {
		cmd.Env = append(cmd.Env, "OTTO_OWNED_QUIT_FAILURE=1")
	}
	rd, e := cmd.StdoutPipe()
	if e != nil {
		cancel()
		t.Fatal(e)
	}
	wr, e := cmd.StdinPipe()
	if e != nil {
		cancel()
		t.Fatal(e)
	}
	private := t.TempDir()
	request := validStart()
	request.DataDir = filepath.Join(private, "profile")
	request.LogDir = filepath.Join(private, "logs")
	request.UIAssetDir = filepath.Join(private, "ui")
	request.SQLWorkerPath = exe
	request.Desktop.Path, request.Daemon.Path = exe, exe
	request.SocketPath = filepath.Join(private, "peer", "host.sock")
	child := &quitProcessChild{cmd: cmd, control: &quitProcessControl{reader: rd, writer: wr}}
	seen := make(chan quitShellObservation, 1)
	release := make(chan struct{})
	done := make(chan struct{})
	var runErr error
	go func() {
		runErr = Run(ctx, request, func(context.Context) (Child, error) {
			if e := cmd.Start(); e != nil {
				return nil, e
			}
			return child, nil
		}, func(shellCtx context.Context, _ Ready) error {
			seen <- quitShellObservation{FromContext(shellCtx), shellCtx}
			// Models final native Quit never returning to App.Run. The test
			// alone releases this callback after checking the prior real join.
			<-release
			return nil
		})
		close(done)
	}()
	t.Cleanup(func() {
		if gate != "" {
			_ = os.WriteFile(gate, []byte("release"), 0600)
		}
		close(release)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			cancel() // Original exec.Cmd authority, never a PID lookup.
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Error("original owned Run did not join")
			}
		}
		cancel()
	})
	select {
	case observation := <-seen:
		return child, observation, done
	case <-done:
		t.Fatalf("original child failed before Ready: %v", runErr)
	case <-time.After(3 * time.Second):
		t.Fatal("original child never reached Ready")
	}
	return nil, quitShellObservation{}, nil
}

func TestOwnedCloseJoinsOriginalBeforeFinalQuitCanReturn(t *testing.T) {
	child, observed, done := quitProcessFixture(t, "", false)
	if observed.owner == nil {
		t.Fatal("Run shell context lacks actual daemon close/join capability")
	}
	if observed.owner.ShutdownComplete() || child.joined.Load() {
		t.Fatal("live child falsely acknowledged shutdown")
	}
	if e := observed.owner.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if !observed.owner.ShutdownComplete() || !child.joined.Load() || child.cmd.ProcessState == nil || !child.cmd.ProcessState.Exited() {
		t.Fatal("final Quit permitted without original OS Wait completion")
	}
	if child.waits.Load() != 1 {
		t.Fatal("original Wait was not sole", child.waits.Load())
	}
	select {
	case <-done:
		t.Fatal("join relied on shell callback returning")
	default:
	}
	copyCtx, cancel := context.WithCancel(observed.ctx)
	defer cancel()
	if FromContext(copyCtx) != observed.owner {
		t.Fatal("context copy replaced acquired owner")
	}
	if e := observed.owner.Close(context.Background()); e != nil || child.waits.Load() != 1 {
		t.Fatal("repeated Close re-waited original child", e)
	}
}

func TestOwnedCloseCancellationRetainsUnprovedJoinAndCanRetry(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "allow-child-exit")
	child, observed, _ := quitProcessFixture(t, gate, false)
	if observed.owner == nil {
		t.Fatal("Run shell context lacks actual daemon close/join capability")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := observed.owner.Close(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal("canceled join did not preserve cancellation", e)
	}
	if observed.owner.ShutdownComplete() || child.joined.Load() {
		t.Fatal("canceled Close falsely acknowledged live child")
	}
	if e := os.WriteFile(gate, []byte("release"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := observed.owner.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if !observed.owner.ShutdownComplete() || !child.joined.Load() || child.waits.Load() != 1 {
		t.Fatal("retry lost original join authority")
	}
}

func TestOwnedCloseConcurrentCallsShareOriginalWaitAndError(t *testing.T) {
	child, observed, _ := quitProcessFixture(t, "", true)
	if observed.owner == nil {
		t.Fatal("Run shell context lacks actual daemon close/join capability")
	}
	results := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() { results <- observed.owner.Close(context.Background()) }()
	}
	for i := 0; i < 4; i++ {
		if e := <-results; e == nil {
			t.Fatal("original child failure was discarded")
		}
	}
	if !observed.owner.ShutdownComplete() || !child.joined.Load() || child.waits.Load() != 1 {
		t.Fatal("concurrent Close duplicated or failed to acknowledge actual Wait")
	}
	if e := observed.owner.Close(context.Background()); e == nil {
		t.Fatal("retry discarded terminal Wait error")
	}
}

func TestUnownedContextHasNoDaemonTerminationAuthority(t *testing.T) {
	if FromContext(context.Background()) != nil || FromContext(nil) != nil {
		t.Fatal("unowned context acquired daemon shutdown authority")
	}
}
