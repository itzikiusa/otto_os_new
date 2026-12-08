package browserlive

import (
	"context"
	"os"
	"os/exec"
	"otto/internal/transcript"
)

// ChromeChild owns the original process handle and a single, retained Wait
// result. Callers never look a process up again by a recyclable numeric PID.
type ChromeChild interface {
	Wait(context.Context) error
	Kill() error
	Done() <-chan struct{}
}
type retainedChromeChild struct {
	cmd    *exec.Cmd
	done   chan struct{}
	result error
	kill   func() error
}

func retainChromeChild(cmd *exec.Cmd, wait func() error, kill func() error) *retainedChromeChild {
	c := &retainedChromeChild{cmd: cmd, done: make(chan struct{}), kill: kill}
	go func() { c.result = wait(); close(c.done) }()
	return c
}
func (c *retainedChromeChild) Wait(ctx context.Context) error {
	select {
	case <-c.done:
		return c.result
	default:
	}
	select {
	case <-c.done:
		return c.result
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (c *retainedChromeChild) Kill() error           { return c.kill() }
func (c *retainedChromeChild) Done() <-chan struct{} { return c.done }

type Launched struct {
	Child         ChromeChild
	Conn          *CDPConn
	BrowserEvents *EventStream
}

// LaunchChrome starts Chromium only when explicitly called by the runtime.
// The request context controls admission, not the lifetime of the owned child.
func LaunchChrome(ctx context.Context, spec LaunchSpec) (*Launched, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	return launchChromeWithStarter(spec, func(cmd *exec.Cmd) (ChromeChild, error) {
		if e := cmd.Start(); e != nil {
			return nil, e
		}
		return retainChromeChild(cmd, cmd.Wait, cmd.Process.Kill), nil
	})
}

func launchChromeWithStarter(spec LaunchSpec, start func(*exec.Cmd) (ChromeChild, error)) (*Launched, error) {
	if e := os.MkdirAll(spec.UserDataDir, 0777); e != nil {
		return nil, e
	}
	RestrictDir(spec.UserDataDir)
	if parent := transcript.ParentPath(spec.LogPath); parent != nil {
		if e := os.MkdirAll(*parent, 0777); e != nil {
			return nil, e
		}
	}
	log, e := os.OpenFile(spec.LogPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0666)
	if e != nil {
		return nil, e
	}
	defer log.Close()
	chromeRead, parentWrite, e := os.Pipe()
	if e != nil {
		return nil, e
	}
	defer chromeRead.Close()
	parentRead, chromeWrite, e := os.Pipe()
	if e != nil {
		parentWrite.Close()
		return nil, e
	}
	defer chromeWrite.Close()
	cmd := exec.Command(spec.Binary, ChromeArgs(spec)...)
	// ExtraFiles[i] is installed at fd 3+i by os/exec's collision-safe remapping.
	// Chrome reads commands on fd3 and writes replies/events on fd4; no debug
	// TCP listener or shell interpolation exists.
	cmd.ExtraFiles = []*os.File{chromeRead, chromeWrite}
	cmd.Stdout = log
	cmd.Stderr = log
	child, e := start(cmd)
	if e != nil {
		parentWrite.Close()
		parentRead.Close()
		return nil, e
	}
	// The child has inherited its two ends. Close our copies before CDP starts,
	// so its process exit reliably delivers EOF to the transport.
	chromeRead.Close()
	chromeWrite.Close()
	conn, events := StartCDP(parentRead, parentWrite)
	return &Launched{Child: child, Conn: conn, BrowserEvents: events}, nil
}
