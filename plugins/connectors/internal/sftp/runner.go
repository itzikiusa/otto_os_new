package sftp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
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
	return &OSRunner{environment: append([]string{}, environment...)}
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
		if b.cancel != nil {
			b.overflow.Store(true)
			b.cancel()
		}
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

type cancellingWriter struct {
	writer io.Writer
	cancel context.CancelFunc
	err    error
}

func (w *cancellingWriter) Write(p []byte) (int, error) {
	n, err := w.writer.Write(p)
	if err != nil {
		w.err = err
		w.cancel()
	}
	return n, err
}

// Run always waits on the original child. The SFTP master belongs to the
// session control socket and deliberately survives each individual batch.
func (r *OSRunner) Run(ctx context.Context, c Command) (Output, error) {
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var overflow atomic.Bool
	stdout := &outputBuffer{limit: diagnosticLimit}
	var stderr interface {
		io.Writer
		Bytes() []byte
	} = &diagnosticBuffer{}
	if c.OutputLimit > 0 {
		// Progress probes keep their existing strict output ceiling.
		stdout = &outputBuffer{limit: c.OutputLimit, overflow: &overflow, cancel: cancel}
		stderr = &outputBuffer{limit: c.OutputLimit, overflow: &overflow, cancel: cancel}
	}
	cmd := exec.CommandContext(childCtx, c.Program, c.Args...)
	cmd.Env = append([]string{}, r.environment...)
	cmd.Stdin = bytes.NewReader(c.Input)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	var stream *cancellingWriter
	if c.Stdout != nil {
		stream = &cancellingWriter{writer: c.Stdout, cancel: cancel}
		cmd.Stdout = stream
	}
	cmd.WaitDelay = 250 * time.Millisecond
	if e := cmd.Start(); e != nil {
		return Output{}, e
	}
	e := cmd.Wait()
	out := Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), ExitCode: cmd.ProcessState.ExitCode(), Status: cmd.ProcessState.String()}
	if stream != nil && stream.err != nil {
		return out, stream.err
	}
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
