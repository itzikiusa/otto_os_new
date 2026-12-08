//go:build darwin || linux

package usage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"otto/internal/usage/ownedtool"
)

// Real private child qualification. Never execute the production curl command,
// provider CLI, downloaded tool, user profile or an executable found by PATH.
type nativeInstallerFixture struct {
	dir     string
	root    *os.Root
	info    os.FileInfo
	files   map[string]os.FileInfo
	started atomic.Bool
	joined  atomic.Bool
	joins   atomic.Int32
}

func newNativeInstallerFixture(t *testing.T, script string) *nativeInstallerFixture {
	t.Helper()
	dir, err := os.MkdirTemp("", "otto-private-installer-")
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("retaining private fixture %s: %v", dir, err)
	}
	info, err := root.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	f := &nativeInstallerFixture{dir: dir, root: root, info: info, files: map[string]os.FileInfo{}}
	t.Cleanup(func() { f.cleanup(t) })
	program, err := root.OpenFile("private-installer", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(program, "#!/bin/sh\n"+script+"\n"); err != nil {
		program.Close()
		t.Fatal(err)
	}
	programInfo, err := program.Stat()
	program.Close()
	if err != nil {
		t.Fatal(err)
	}
	f.files["private-installer"] = programInfo
	return f
}

func (f *nativeInstallerFixture) cleanup(t *testing.T) {
	t.Helper()
	if f.started.Load() && !f.joined.Load() {
		// No TempDir automatic removal may run while native/copy writers own it.
		t.Logf("retaining unjoined original installer fixture: %s", f.dir)
		return
	}
	for name, original := range f.files {
		current, err := f.root.Lstat(name)
		if err != nil || !current.Mode().IsRegular() || !os.SameFile(original, current) {
			t.Errorf("retaining changed private fixture %s/%s: %v", f.dir, name, err)
			return
		}
		// Only exact known ordinary files through the original root descriptor;
		// never recursively remove a replacement or an unknown namespace.
		if err := f.root.Remove(name); err != nil {
			t.Error(err)
			return
		}
	}
	if err := f.root.Close(); err != nil {
		t.Error(err)
		return
	}
	current, err := os.Lstat(f.dir)
	if err != nil || !current.IsDir() || !os.SameFile(f.info, current) {
		t.Errorf("retaining replaced fixture root %s: %v", f.dir, err)
		return
	}
	if err = os.Remove(f.dir); err != nil {
		t.Error(err) // Nonrecursive: unknown entries are preserved.
	}
}

func (f *nativeInstallerFixture) command() *exec.Cmd {
	// Borrow the exact installer process configuration, then select only this
	// fixture's absolute script/arguments and private environment for execution.
	cmd := installerCommand(f.dir)
	cmd.Path = filepath.Join(f.dir, "private-installer")
	cmd.Args = []string{cmd.Path}
	cmd.Err = nil // The selected absolute fixture, never ambient shell discovery.
	cmd.Env = []string{"PATH=", "HOME=" + f.dir, "READY=" + filepath.Join(f.dir, "ready")}
	return cmd
}

func (f *nativeInstallerFixture) start(cmd *exec.Cmd) error {
	f.started.Store(true) // Retain even while native Start is still in flight.
	if err := cmd.Start(); err != nil {
		f.joined.Store(true) // Start failed without an admitted original child.
		return err
	}
	return nil
}

type nativeInstallerJoin struct {
	original *ownedtool.Child
	fixture  *nativeInstallerFixture
}

func (n nativeInstallerJoin) Join(ctx context.Context) error {
	n.fixture.joins.Add(1)
	err := n.original.Join(ctx)
	// The real synchronous protocol cannot return before positive native,
	// observer and sole-Wait proof, even when preserving its first diagnostic.
	n.fixture.joined.Store(true)
	return err
}

func (f *nativeInstallerFixture) own(cmd *exec.Cmd) ownedtool.Waiter {
	return nativeInstallerJoin{ownedtool.Started(cmd), f}
}

func TestUsageInstallerNativeNaturalCaptureAndExitStatus(t *testing.T) {
	for _, code := range []int{0, 7} {
		t.Run(fmt.Sprintf("exit-%d", code), func(t *testing.T) {
			script := "i=0\nwhile [ $i -lt 2048 ]; do printf 'complete private stdout\\n'; i=$((i+1)); done\nprintf 'complete private stderr\\n' >&2\nexit " + fmt.Sprint(code)
			f := newNativeInstallerFixture(t, script)
			cmd := f.command()
			out, err := installOwned(context.Background(), cmd, f.start, f.own)
			if err != nil || out.Success != (code == 0) || string(out.Stderr) != "complete private stderr\n" {
				t.Fatal("source installer capture/exit behavior changed", out, err)
			}
			if !f.joined.Load() || f.joins.Load() != 1 || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
				t.Fatal("actual installer returned before original join", f.joined.Load(), f.joins.Load(), cmd.ProcessState)
			}
			stdout, ok := cmd.Stdout.(*bytes.Buffer)
			if !ok || stdout.String() != strings.Repeat("complete private stdout\n", 2048) || cmd.WaitDelay != time.Second {
				t.Fatal("complete captured stdout or original WaitDelay lost")
			}
		})
	}
}

func (f *nativeInstallerFixture) waitReady(ctx context.Context) error {
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		file, err := f.root.OpenFile("ready", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err == nil {
			info, statErr := file.Stat()
			var raw []byte
			if statErr == nil && info.Mode().IsRegular() {
				raw, err = io.ReadAll(io.LimitReader(file, 16))
			}
			file.Close()
			if statErr == nil && err == nil && string(raw) == "ready" {
				f.files["ready"] = info
				return nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func TestUsageInstallerNativeParentCancellationJoinsInheritedCapture(t *testing.T) {
	f := newNativeInstallerFixture(t, "printf 'stdout before cancellation\\n'\nprintf 'stderr before cancellation\\n' >&2\n/bin/sleep 30 &\nprintf ready > \"$READY\"\nwait")
	cmd := f.command()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		out InstallOutput
		err error
	}
	done := make(chan result, 1)
	go func() { out, err := installOwned(ctx, cmd, f.start, f.own); done <- result{out, err} }()
	readyCtx, readyCancel := context.WithTimeout(context.Background(), 2*time.Second)
	readyErr := f.waitReady(readyCtx)
	readyCancel()
	cancel()
	select {
	case result := <-done:
		if readyErr != nil {
			t.Fatal("private child readiness failed", readyErr, result.err)
		}
		if result.err != nil || result.out.Success || string(result.out.Stderr) != "stderr before cancellation\n" {
			t.Fatal("source cancellation/ExitError/capture behavior changed", result.out, result.err)
		}
		if !f.joined.Load() || f.joins.Load() != 1 || cmd.ProcessState == nil {
			t.Fatal("installer cancellation returned without original join")
		}
	case <-time.After(7 * time.Second):
		t.Fatal("original installer cleanup unproved; retaining private fixture", f.dir)
	}
}
