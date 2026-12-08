package sshruntime

import (
	"context"
	"io"
	"os"
	"os/exec"
	"otto/internal/sshplan"
	"time"
)

type Process interface {
	Wait() error
	Kill() error
}
type Starter interface {
	Start(context.Context, sshplan.CommandSpec, io.Writer) (Process, error)
}
type StarterFunc func(context.Context, sshplan.CommandSpec, io.Writer) (Process, error)

func (f StarterFunc) Start(ctx context.Context, s sshplan.CommandSpec, w io.Writer) (Process, error) {
	return f(ctx, s, w)
}

type OSStarter struct{ DrainTimeout time.Duration }
type osProcess struct{ cmd *exec.Cmd }

func (p *osProcess) Wait() error { return p.cmd.Wait() }
func (p *osProcess) Kill() error {
	e := p.cmd.Process.Kill()
	if e == os.ErrProcessDone {
		return nil
	}
	return e
}

// Start does not attach request lifetime to an established shared tunnel. Open
// handles cancellation until readiness; the returned owner closes/reaps it.
func (o OSStarter) Start(ctx context.Context, s sshplan.CommandSpec, stderr io.Writer) (Process, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	cmd := exec.Command(s.Program, s.Args...)
	cmd.Env = os.Environ()
	for _, pair := range s.Env {
		cmd.Env = append(cmd.Env, pair[0]+"="+pair[1])
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = stderr
	cmd.WaitDelay = o.DrainTimeout
	if cmd.WaitDelay <= 0 {
		cmd.WaitDelay = 2 * time.Second
	}
	if e := cmd.Start(); e != nil {
		return nil, e
	}
	return &osProcess{cmd: cmd}, nil
}
