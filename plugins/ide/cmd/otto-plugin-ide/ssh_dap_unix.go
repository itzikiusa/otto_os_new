//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const sshDebugDAPProtocol = "1"
const sshDebugDAPArgs = "OTTO_IDE_SSH_DAP_ARGS"
const maxSSHDebugDAPArgs = 96 * 1024

func runSSHDebugDAP() error {
	args, err := takeSSHDebugDAPArgs()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return serveSSHDebugDAP(ctx, args, os.Stdin, os.Stdout)
}

func takeSSHDebugDAPArgs() ([]string, error) {
	encoded := os.Getenv(sshDebugDAPArgs)
	if err := os.Unsetenv(sshDebugDAPArgs); err != nil {
		return nil, err
	}
	return decodeSSHDebugDAPArgs(encoded)
}

func decodeSSHDebugDAPArgs(encoded string) ([]string, error) {
	var args []string
	if len(encoded) > maxSSHDebugDAPArgs || json.Unmarshal([]byte(encoded), &args) != nil ||
		len(args) < 4 || args[0] != "-T" || args[len(args)-3] != "--" ||
		args[len(args)-2] == "" || !strings.HasPrefix(args[len(args)-1], "sh -lc ") {
		return nil, errors.New("invalid host-provided SSH debugger launch")
	}
	return args, nil
}

func serveSSHDebugDAP(ctx context.Context, args []string, input io.Reader, output io.Writer) error {
	lifetime, cancel := context.WithCancel(ctx)
	defer cancel()
	// Keep SSH and its configured subprocesses in the host's worker process group.
	cmd := exec.CommandContext(lifetime, "ssh", args...)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	if _, err := io.WriteString(output, sshDebugDAPProtocol+"\n"); err != nil {
		cancel()
		_ = cmd.Wait()
		return err
	}
	inputDone := make(chan error, 1)
	outputDone := make(chan error, 1)
	go func() {
		// The first bytes can be a host-generated shell environment preamble.
		// Relay the stream without parsing or storing adapter data.
		_, err := io.Copy(stdin, input)
		_ = stdin.Close()
		inputDone <- err
	}()
	go func() {
		_, err := io.Copy(output, stdout)
		outputDone <- err
	}()

	var relayErr error
	select {
	case relayErr = <-inputDone:
		if relayErr == nil {
			// The existing remote EOF watcher allows a one-second termination grace.
			timer := time.NewTimer(1500 * time.Millisecond)
			defer timer.Stop()
			select {
			case relayErr = <-outputDone:
			case <-timer.C:
				cancel()
			case <-ctx.Done():
			}
		}
	case relayErr = <-outputDone:
	case <-ctx.Done():
	}
	if relayErr != nil {
		cancel()
	}
	// A peer that closes stdout must not strand the verified worker indefinitely.
	reap := time.AfterFunc(150*time.Millisecond, cancel)
	defer reap.Stop()
	if waitErr := cmd.Wait(); relayErr == nil {
		return waitErr
	}
	return relayErr
}
