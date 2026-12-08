//go:build darwin || linux

package codexapp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"otto/internal/pty"
)

const shutdownGrace = 250 * time.Millisecond

type ownedProcess struct {
	cmd    *exec.Cmd
	stdin  *os.File
	stdout *os.File
	stderr *os.File
}

func startOwnedProcess(o Options) (*ownedProcess, error) {
	if err := pty.RequireChildObserver(); err != nil {
		return nil, err
	}
	// Resolution against the selected child environment belongs to the manager.
	// exec.Command must not silently use the parent's PATH for this constructor.
	if !filepath.IsAbs(o.Program) || !filepath.IsAbs(o.Dir) {
		return nil, errors.New("app-server requires an absolute prepared program and directory")
	}
	inRead, inWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		_ = inRead.Close()
		_ = inWrite.Close()
		return nil, err
	}
	errRead, errWrite, err := os.Pipe()
	if err != nil {
		_ = inRead.Close()
		_ = inWrite.Close()
		_ = outRead.Close()
		_ = outWrite.Close()
		return nil, err
	}
	files := []*os.File{inRead, inWrite, outRead, outWrite, errRead, errWrite}
	cmd := exec.Command(o.Program, o.Args...)
	cmd.Dir = o.Dir
	cmd.Env = append([]string{}, o.Env...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inRead, outWrite, errWrite
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err = cmd.Start(); err != nil {
		for _, file := range files {
			_ = file.Close()
		}
		return nil, fmt.Errorf("start app-server: %w", err)
	}
	_ = inRead.Close()
	_ = outWrite.Close()
	_ = errWrite.Close()
	return &ownedProcess{cmd: cmd, stdin: inWrite, stdout: outRead, stderr: errRead}, nil
}

func (c *Client) supervise(parent context.Context) {
	// The shared nonreaping observer retains the child PID through every final
	// group signal. There is one eventual Wait, only in this function.
	observed := make(chan error, 1)
	observerDone := make(chan struct{})
	go func() { defer close(observerDone); observed <- pty.ObserveChildExitUnreaped(c.process.cmd.Process.Pid) }()
	seen := false
	var observationError error
	select {
	case <-parent.Done():
		c.stop(parent.Err())
	case <-c.ctx.Done():
	case observationError = <-observed:
		seen = true
		if observationError == nil {
			// Drain final complete/truncated frames before classifying an exit.
			// Descendants holding stdout cannot postpone cleanup indefinitely.
			timer := time.NewTimer(shutdownGrace)
			select {
			case <-c.stdoutDone:
			case <-c.ctx.Done():
			case <-timer.C:
			}
			timer.Stop()
			c.stop(ErrClosed)
		} else {
			c.stop(fmt.Errorf("observe app-server child: %w", observationError))
		}
	}
	_ = c.process.stdin.Close()
	// Never send a signal after sole Wait releases the owned PID. A failed
	// nonreaping observer cannot prove that group identity is still ours.
	if observationError == nil {
		_ = syscall.Kill(-c.process.cmd.Process.Pid, syscall.SIGTERM)
		if !seen {
			timer := time.NewTimer(shutdownGrace)
			select {
			case observationError = <-observed:
				seen = true
			case <-timer.C:
			}
			timer.Stop()
		}
		if observationError == nil {
			_ = syscall.Kill(-c.process.cmd.Process.Pid, syscall.SIGKILL)
		}
	}
	_ = c.process.stdout.Close()
	_ = c.process.stderr.Close()
	if !seen {
		observationError = <-observed
	}
	<-observerDone
	waitError := c.process.cmd.Wait()
	if c.operationError() == nil {
		if waitError != nil {
			c.stop(fmt.Errorf("app-server exited: %w", waitError))
		} else {
			c.stop(ErrClosed)
		}
	}
	c.workers.Wait()
	close(c.incoming)
	close(c.done)
}
