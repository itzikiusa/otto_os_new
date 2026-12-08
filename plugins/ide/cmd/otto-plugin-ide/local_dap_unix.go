//go:build unix

package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/itzikiusa/otto-plugin-ide/internal/localdap"
)

func supportsLocalDAP(profile string) bool {
	return profile == "dlv" || profile == "lldb-dap" || profile == "node-inspector"
}

func runLocalDAP(args []string) error {
	if len(args) >= 3 && args[0] == "node-inspector" &&
		filepath.IsAbs(args[1]) && filepath.Base(args[1]) == "node" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		return localdap.RunNodeInspector(ctx, args[1], args[2:], os.Stdin, os.Stderr)
	}
	if len(args) != 2 || !supportsLocalDAP(args[0]) ||
		!filepath.IsAbs(args[1]) || filepath.Base(args[1]) != args[0] {
		return errors.New("local debug protocol requires a built-in profile and its absolute adapter executable")
	}
	executable := args[1]
	if args[0] == "lldb-dap" {
		// Stdio is already the adapter protocol; replacing the process keeps
		// the host's process-group ownership and exact native DAP events.
		return syscall.Exec(executable, []string{executable}, os.Environ())
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return localdap.RunDelve(ctx, executable, os.Stdin, os.Stdout, os.Stderr)
}
