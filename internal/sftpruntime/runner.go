package sftpruntime

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var ErrOutputLimit = errors.New("SFTP probe output limit exceeded")

type OSRunner struct{ environment []string }

func NewOSRunner(environment []string) *OSRunner {
	if environment == nil {
		environment = os.Environ()
	}
	return &OSRunner{environment: withUTF8Locale(environment)}
}

func defaultUTF8Locale() string {
	if runtime.GOOS == "darwin" {
		return "UTF-8"
	}
	return "C.UTF-8"
}

func isUTF8Locale(value string) bool {
	v := strings.ToLower(strings.TrimSpace(value))
	return strings.Contains(v, "utf-8") || strings.Contains(v, "utf8")
}

// withUTF8Locale ensures OpenSSH sftp runs with a UTF-8 LC_CTYPE locale even
// under macOS LaunchServices/.app/launchd (where LANG/LC_CTYPE are unset) or
// C/POSIX environments, preventing octal escaping of UTF-8 filenames in ls.
func withUTF8Locale(env []string) []string {
	var lcAll, lcCtype, lang string
	for _, entry := range env {
		key, val, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch key {
		case "LC_ALL":
			lcAll = val
		case "LC_CTYPE":
			lcCtype = val
		case "LANG":
			lang = val
		}
	}
	effective := lcAll
	if effective == "" {
		effective = lcCtype
	}
	if effective == "" {
		effective = lang
	}
	if isUTF8Locale(effective) {
		return append([]string{}, env...)
	}
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if ok && (key == "LC_ALL" || key == "LC_CTYPE") {
			continue
		}
		out = append(out, entry)
	}
	return append(out, "LC_CTYPE="+defaultUTF8Locale())
}

type outputBuffer struct {
	mu       sync.Mutex
	buffer   bytes.Buffer
	limit    int
	overflow *atomic.Bool
	cancel   context.CancelFunc
}

func (b *outputBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if b.limit > 0 && b.buffer.Len()+n > b.limit {
		remaining := b.limit - b.buffer.Len()
		if remaining > 0 {
			b.buffer.Write(p[:remaining])
		}
		b.overflow.Store(true)
		b.cancel()
		return n, nil
	}
	b.buffer.Write(p)
	return n, nil
}
func (b *outputBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buffer.Bytes()...)
}

// Run always waits on the original child. The SFTP master belongs to the
// session control socket and deliberately survives each individual batch.
func (r *OSRunner) Run(ctx context.Context, c Command) (Output, error) {
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var overflow atomic.Bool
	stdout := &outputBuffer{limit: c.OutputLimit, overflow: &overflow, cancel: cancel}
	stderr := &outputBuffer{limit: c.OutputLimit, overflow: &overflow, cancel: cancel}
	cmd := exec.CommandContext(childCtx, c.Program, c.Args...)
	cmd.Env = append([]string{}, r.environment...)
	cmd.Stdin = bytes.NewReader(c.Input)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 250 * time.Millisecond
	if e := cmd.Start(); e != nil {
		return Output{}, e
	}
	e := cmd.Wait()
	out := Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), ExitCode: cmd.ProcessState.ExitCode(), Status: cmd.ProcessState.String()}
	if overflow.Load() {
		return out, ErrOutputLimit
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(e, &exit) {
		return out, nil
	}
	if errors.Is(e, io.EOF) {
		e = nil
	}
	return out, e
}
