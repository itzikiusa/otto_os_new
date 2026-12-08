package usage

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os/exec"
	"otto/internal/ownedcommand"
	"otto/internal/usage/ownedtool"
	"syscall"
	"time"
)

type InstallOutput struct {
	Success bool
	Stderr  []byte
}
type Installer interface {
	Install(context.Context, string) (InstallOutput, error)
}
type InstallOptions struct {
	Runner         Installer
	Home           func() (string, error)
	Logger         *slog.Logger
	DownloadClient *http.Client // captured transport; cannot override official pins/URL
}
type shellInstaller struct{}

func installerCommand(dir string) *exec.Cmd {
	cmd := exec.Command("sh", "-c", "curl -fsSL https://clickhouse.com/ | sh")
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	return cmd
}

func (shellInstaller) Install(ctx context.Context, dir string) (InstallOutput, error) {
	return installOwned(ctx, installerCommand(dir), (*exec.Cmd).Start, func(cmd *exec.Cmd) ownedtool.Waiter { return ownedtool.Started(cmd) })
}

func installOwned(ctx context.Context, cmd *exec.Cmd, start func(*exec.Cmd) error, own func(*exec.Cmd) ownedtool.Waiter) (InstallOutput, error) {
	if err := ctx.Err(); err != nil {
		return InstallOutput{}, err
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := start(cmd); err != nil {
		return InstallOutput{}, err
	}
	// No exec watchCtx may race a raw group callback against Process.Wait.
	// The original lease owns notification, retirement and the only Wait.
	child := own(cmd)
	err := child.Join(ctx)
	var unknown ownedcommand.OwnershipError
	if errors.As(err, &unknown) {
		// Join has now proved cleanup. Preserve the original cancellation or
		// first diagnostic instead of presenting incomplete output as success.
		if ctx.Err() != nil {
			return InstallOutput{}, ctx.Err()
		}
		return InstallOutput{}, err
	}
	out := InstallOutput{Success: err == nil, Stderr: stderr.Bytes()}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return out, err
		}
	}
	return out, nil
}
