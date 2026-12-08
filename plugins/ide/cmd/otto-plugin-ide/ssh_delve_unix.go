//go:build unix

package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

const sshDebugDelveProtocol = "1"

func runSSHDebugDelve() error {
	args, err := takeSSHDebugDAPArgs()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return serveSSHDebugDelve(ctx, args, os.Stdin, os.Stdout, os.Stderr)
}

func serveSSHDebugDelve(ctx context.Context, args []string, input *os.File, output io.Writer, diagnostic *os.File) error {
	// Delve communicates over the host-owned forward. The launch pipe carries
	// only the environment preamble and keeps the native remote watcher alive.
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Stdin, cmd.Stderr = input, diagnostic
	logs, childOutput, err := os.Pipe()
	if err != nil {
		return err
	}
	defer logs.Close()
	stop := context.AfterFunc(ctx, func() { _ = logs.Close() })
	defer stop()
	cmd.Stdout = childOutput
	err = cmd.Start()
	_ = childOutput.Close()
	if err != nil {
		return err
	}
	// Header only marks successful local SSH creation. The host still waits
	// for the actual listening-port line on either diagnostic stream.
	if _, err = io.WriteString(output, sshDebugDelveProtocol+"\n"); err == nil {
		_, err = io.Copy(output, logs)
	}
	if err != nil {
		_ = cmd.Process.Kill()
	}
	status := cmd.Wait()
	if err != nil {
		return err
	}
	return status
}
