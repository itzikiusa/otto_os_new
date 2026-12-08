package history

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/itzikiusa/otto-plugin-git/internal/gitprocess"
)

const stdoutCeiling = 128 * 1024 * 1024

type LocalGit struct {
	repoPath string
}

type commandResult struct {
	stdout []byte
	stderr []byte
	code   int
	cut    bool
}

type boundedWriter struct {
	buf     bytes.Buffer
	limit   int
	cancel  context.CancelFunc
	stop    func([]byte) bool
	cut     bool
	matched bool
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	if w.cut || w.matched {
		return len(p), nil
	}
	n := min(w.limit-w.buf.Len(), len(p))
	_, _ = w.buf.Write(p[:n])
	switch {
	case w.stop != nil && w.stop(w.buf.Bytes()):
		w.matched = true
	case n < len(p):
		w.cut = true
	}
	if (w.matched || w.cut) && w.cancel != nil {
		w.cancel()
	}
	return len(p), nil
}

func (g *LocalGit) capture(parent context.Context, args []string, limit int, truncate bool, stop func([]byte) bool, timeout time.Duration) (commandResult, error) {
	if timeout == 0 {
		timeout = 30 * time.Second
		seconds, err := strconv.ParseUint(strings.TrimSpace(os.Getenv("OTTO_GIT_TIMEOUT_SECS")), 10, 64)
		if err == nil && seconds > 0 && seconds <= uint64((1<<63-1)/time.Second) {
			timeout = time.Duration(seconds) * time.Second
		}
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = g.repoPath
	cmd.Env = append(cmd.Environ(),
		"GIT_CONFIG_PARAMETERS='core.fsmonitor=false' 'core.hooksPath="+os.DevNull+"' 'protocol.ext.allow=never'",
		"GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "LC_ALL=C",
	)
	gitprocess.ConfigureCancellation(cmd)
	cmd.WaitDelay = time.Second
	out := boundedWriter{limit: limit, cancel: cancel, stop: stop}
	stderr := boundedWriter{limit: 1024 * 1024}
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	result := commandResult{stdout: out.buf.Bytes(), stderr: stderr.buf.Bytes(), cut: out.cut}
	if parent.Err() != nil {
		return commandResult{}, parent.Err()
	}
	if out.matched || out.cut && truncate {
		return result, nil
	}
	if out.cut {
		return commandResult{}, fmt.Errorf("git output exceeded its %d-byte limit", limit)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return commandResult{}, fmt.Errorf("git timed out after %s", timeout)
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return commandResult{}, fmt.Errorf("run git: %w", err)
		}
		result.code = exit.ExitCode()
	}
	return result, nil
}

func classifyError(stderr, stdout string, code int) error {
	for _, value := range []string{stderr, stdout} {
		if line, _, _ := strings.Cut(strings.TrimSpace(value), "\n"); line != "" {
			return errors.New(line)
		}
	}
	return fmt.Errorf("git exited with status %d", code)
}

func (g *LocalGit) RunRead(ctx context.Context, args []string) (string, error) {
	result, err := g.capture(ctx, args, stdoutCeiling, false, nil, 0)
	if err != nil {
		return "", err
	}
	if result.code != 0 {
		return "", classifyError(lossyUTF8(result.stderr), lossyUTF8(result.stdout), result.code)
	}
	return lossyUTF8(result.stdout), nil
}

func (g *LocalGit) HeadExists(ctx context.Context) bool {
	_, err := g.RunRead(ctx, []string{"rev-parse", "-q", "--verify", "HEAD^{commit}"})
	return err == nil
}
