package lsp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"otto/internal/ownedcommand"
	"strings"
)

// NewProcessSpawner borrows the daemon's retained stdio executor. Readiness
// request cancellation never owns the warm server's lifetime; Pool.Close does.
func NewProcessSpawner(life context.Context, executor *ownedcommand.Executor, loggers ...*slog.Logger) (Spawner, error) {
	if life == nil || executor == nil {
		return nil, errors.New("LSP process spawner requires actual owner and executor")
	}
	logger := slog.Default()
	if len(loggers) > 0 && loggers[0] != nil {
		logger = loggers[0]
	}
	return func(request context.Context, key PoolKey, command string, args []string) (ServerIO, error) {
		if e := request.Err(); e != nil {
			return ServerIO{}, e
		}
		stream, e := executor.StartStream(life, ownedcommand.Command{Program: command, Args: append([]string{}, args...), Dir: key.Root})
		if e != nil {
			return ServerIO{}, e
		}
		stderrDone := make(chan struct{})
		go func() { defer close(stderrDone); drainStderr(life, stream.Stderr, logger, key.Lang) }()
		return ServerIO{Reader: stream.Stdout, Writer: stream.Stdin, Close: func(ctx context.Context) error {
			if e := stream.Close(ctx); e != nil {
				return e
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-stderrDone:
				return nil
			}
		}}, nil
	}, nil
}

// Preserve every stderr byte at debug level without accumulating an unbounded
// unterminated server line. Normal source lines remain single log records;
// long lines are emitted as bounded fragments with the same language context.
func drainStderr(ctx context.Context, input io.Reader, logger *slog.Logger, lang string) {
	reader := bufio.NewReader(input)
	for {
		part, err := reader.ReadSlice('\n')
		if len(part) > 0 {
			line := string(part)
			if err != bufio.ErrBufferFull {
				line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			}
			logger.DebugContext(ctx, "lsp stderr", "lang", lang, "line", line, "fragment", err == bufio.ErrBufferFull)
		}
		if err != nil && err != bufio.ErrBufferFull {
			return
		}
	}
}
