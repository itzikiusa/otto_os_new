//go:build !unix

package main

import (
	"context"
	"os"
	"os/exec"
	"os/signal"

	"github.com/itzikiusa/otto-plugin-ide/internal/locallsp"
)

func launchOnStdio(plan locallsp.LocalLaunch) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	cmd := exec.CommandContext(ctx, plan.Executable, plan.Args...)
	cmd.Dir, cmd.Env = plan.Root, plan.Env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
