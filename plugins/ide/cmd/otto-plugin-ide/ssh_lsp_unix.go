//go:build unix

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/itzikiusa/otto-plugin-ide/internal/locallsp"
)

const sshEditorLSPProtocol = "1"
const sshEditorLSPArgs = "OTTO_IDE_SSH_LSP_ARGS"

func runSSHEditorLSP() error {
	var args []string
	if err := json.Unmarshal([]byte(os.Getenv(sshEditorLSPArgs)), &args); err != nil || len(args) < 4 || args[0] != "-T" || args[len(args)-3] != "--" {
		return errors.New("missing or invalid host-provided SSH LSP launch")
	}
	// The child uses the host's prefiltered environment without the private launch DTO.
	if err := os.Unsetenv(sshEditorLSPArgs); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return serveSSHLSP(ctx, args)
}

func serveSSHLSP(ctx context.Context, args []string) error {
	lifetime, cancel := context.WithCancel(ctx)
	defer cancel()
	// Keep OpenSSH and any ProxyJump subprocesses in the worker's host-owned
	// process group. The host's group kill handles daemon shutdown and forced eviction.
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
		return fmt.Errorf("start SSH language server: %w", err)
	}

	inputDone := make(chan error, 1)
	outputDone := make(chan error, 1)
	go func() {
		err := locallsp.RelayMessages(stdin, bufio.NewReader(os.Stdin), locallsp.MaxBodyBytes)
		_ = stdin.Close()
		inputDone <- err
	}()
	go func() {
		// The host can fail one oversized response and continue. Relay up to its
		// skippable-frame limit without buffering the declared body here.
		outputDone <- locallsp.RelayMessages(os.Stdout, bufio.NewReader(stdout), 1<<30)
	}()

	var relayErr error
	select {
	case relayErr = <-inputDone:
		if relayErr == nil {
			// Give SSH a short opportunity to finish when the host closes stdin.
			timer := time.NewTimer(150 * time.Millisecond)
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
	// A peer can close stdout and still refuse to exit.
	reap := time.AfterFunc(150*time.Millisecond, cancel)
	defer reap.Stop()
	if waitErr := cmd.Wait(); relayErr == nil {
		return waitErr
	}
	return relayErr
}
