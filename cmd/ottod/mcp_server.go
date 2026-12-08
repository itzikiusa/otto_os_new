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

// mcpServerIO borrows protocol handles. On cancellation the caller must unblock
// both Read and Write; callbacks may run concurrently and must finish. Ordinary
// EOF/errors do not close borrowed handles. No reader/writer goroutine is hidden
// behind a return: RunServer is synchronous, and both interruption callbacks are
// stopped or joined before this adapter returns.
type mcpServerIO struct {
	Reader         io.Reader
	Writer         io.Writer
	InterruptRead  func() error
	InterruptWrite func() error
}

// runMCPServer preserves frozen1f ottod/src/main.rs's error prefix and exit1,
// delegating protocol/token/profile/governed HTTP semantics to the real leaf.
func runMCPServer(ctx context.Context, args []string, streams mcpServerIO, options mcpstdio.Options) int {
	if options.Stderr == nil {
		return 1 // Invalid internal composition cannot invent diagnostics ownership.
	}
	fail := func(err error) int {
		fmt.Fprintf(options.Stderr, "ottod mcp-server: %v\n", err)
		return 1
	}
	if ctx == nil || streams.Reader == nil || streams.Writer == nil || streams.InterruptRead == nil || streams.InterruptWrite == nil {
		return fail(errors.New("MCP server requires explicit context, protocol IO and owned interruption callbacks"))
	}
	options.Args = append([]string(nil), args...)
	readDone, writeDone := make(chan struct{}), make(chan struct{})
	stopRead := context.AfterFunc(ctx, func() {
		defer close(readDone)
		_ = streams.InterruptRead()
	})
	stopWrite := context.AfterFunc(ctx, func() {
		defer close(writeDone)
		_ = streams.InterruptWrite()
	})
	join := func(stop func() bool, done <-chan struct{}) {
		if !stop() {
			<-done
		}
	}
	// Register both before entry. One held callback must not prevent the other
	// from unblocking an active protocol operation during cancellation.
	err := mcpstdio.RunServer(ctx, streams.Reader, streams.Writer, options)
	join(stopRead, readDone)
	join(stopWrite, writeDone)
	if err == nil {
		err = ctx.Err() // A cancellation-induced EOF is not successful completion.
	}
	if err != nil {
		return fail(err)
	}
	return 0
}

// dispatchMCPServer must run after the earlier source helpers and before the
// daemon's signal context/config/profile/log/database boot. It selects only the
// first argument. Root owns that main.go integration; constructing the options
// below neither loads configuration nor opens a user's profile.
func dispatchMCPServer(args []string) (int, bool) {
	if len(args) == 0 || args[0] != "mcp-server" {
		return 0, false
	}
	// Rust std startup ignores SIGPIPE: a closed protocol output is a reported
	// write error/exit1. Go otherwise terminates writes to fd1 via SIGPIPE. Keep
	// SIGINT/SIGTERM defaults; this external helper has no daemon signal actor.
	signal.Ignore(syscall.SIGPIPE)
	options := mcpstdio.Options{
		LookupEnv: os.LookupEnv,
		ReadFile:  os.ReadFile,
		FallbackBase: func() (string, error) {
			// Source calls Config::load only after a nonempty token and absent or
			// blank OTTO_MCP_BASE. Keep the rewrite's explicit development config
			// defaults (currently17700), rather than contacting installed7700.
			return fmt.Sprintf("http://127.0.0.1:%d", config.Load().Port), nil
		},
		Version:    daemon.BuildVersion,
		HTTPClient: mcpstdio.NewHTTPClient,
		Stderr:     os.Stderr,
	}
	streams := mcpServerIO{Reader: os.Stdin, Writer: os.Stdout,
		InterruptRead: os.Stdin.Close, InterruptWrite: os.Stdout.Close}
	return runMCPServer(context.Background(), args, streams, options), true
}
