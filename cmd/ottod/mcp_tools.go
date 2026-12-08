package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"otto/internal/config"
	"otto/internal/daemon"
	"otto/internal/mcpstdio"
)

// mcpToolsIO carries trusted process-owner interruption. Unlike the sequential
// external helper, RunTools itself owns concurrent IO/call/audit tasks and joins
// them; this adapter introduces no additional reader or cancellation goroutine.
type mcpToolsIO struct {
	Reader         io.Reader
	Writer         io.Writer
	InterruptRead  func() error
	InterruptWrite func() error
}

func runMCPTools(ctx context.Context, args []string, streams mcpToolsIO, options mcpstdio.Options) int {
	if options.Stderr == nil {
		return 1
	}
	fail := func(err error) int { fmt.Fprintf(options.Stderr, "ottod mcp-tools: %v\n", err); return 1 }
	if ctx == nil || streams.Reader == nil || streams.Writer == nil || streams.InterruptRead == nil || streams.InterruptWrite == nil {
		return fail(errors.New("MCP tools requires explicit context, protocol IO and owned interruption callbacks"))
	}
	options.Args = append([]string(nil), args...)
	err := mcpstdio.RunTools(ctx, mcpstdio.ToolsIO{Reader: streams.Reader, Writer: streams.Writer, InterruptRead: func() { _ = streams.InterruptRead() }, InterruptWrite: func() { _ = streams.InterruptWrite() }}, options)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return fail(err)
	}
	return 0
}

// dispatchMCPTools selects only the first source argument, before daemon signal,
// configuration, profile, logging and state boot. Root owns main.go wiring.
func dispatchMCPTools(args []string) (int, bool) {
	if len(args) == 0 || args[0] != "mcp-tools" {
		return 0, false
	}
	// Rust startup ignores SIGPIPE. Preserve a broken protocol pipe as the
	// actor's logged write error rather than Go's fd1 process termination.
	// SIGINT/SIGTERM retain process defaults; no daemon signal actor is installed.
	signal.Ignore(syscall.SIGPIPE)
	options := mcpstdio.Options{LookupEnv: os.LookupEnv, ReadFile: os.ReadFile, FallbackBase: func() (string, error) { return fmt.Sprintf("http://127.0.0.1:%d", config.Load().Port), nil }, Version: daemon.BuildVersion, HTTPClient: mcpstdio.NewHTTPClient, Stderr: os.Stderr}
	streams := mcpToolsIO{Reader: os.Stdin, Writer: os.Stdout, InterruptRead: os.Stdin.Close, InterruptWrite: os.Stdout.Close}
	return runMCPTools(context.Background(), args, streams, options), true
}
