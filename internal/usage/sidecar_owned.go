package usage

import (
	"context"
	"errors"
	"io"
	"os"
	"otto/internal/ownedcommand"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type sidecarStream interface {
	Input() io.WriteCloser
	Output() io.ReadCloser
	ErrorOutput() io.ReadCloser
	PID() int
	RequestTermination() error
	Wait(context.Context) error
	Close(context.Context) error
	Joined() bool
}
type sidecarExecutor interface{ Close(context.Context) error }
type liveSidecarStream struct{ *ownedcommand.Stream }

func (s liveSidecarStream) Input() io.WriteCloser      { return s.Stdin }
func (s liveSidecarStream) Output() io.ReadCloser      { return s.Stdout }
func (s liveSidecarStream) ErrorOutput() io.ReadCloser { return s.Stderr }

type ownedSidecarProcess struct {
	stream   sidecarStream
	executor sidecarExecutor
	cleanup  func() error
	grace    time.Duration
	alive    atomic.Bool
	waitDone chan struct{}
	readers  sync.WaitGroup
	stop     sync.Mutex
	stopped  bool
	stopErr  error
}

func startOwnedSidecar(ctx context.Context, bin, dir, cfg string) (*ownedSidecarProcess, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scratch, err := os.MkdirTemp(dir, ".server-owner-")
	if err != nil {
		return nil, internal("clickhouse owner scratch: ", err)
	}
	scratch, err = filepath.Abs(scratch)
	if err != nil {
		return nil, err
	}
	// Preserve existing ClickHouse environment semantics while making watchdog
	// disabling unambiguous. Server lifetime is independent of readiness ctx.
	environment := []string{}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "CLICKHOUSE_WATCHDOG_ENABLE=") {
			environment = append(environment, entry)
		}
	}
	environment = append(environment, "CLICKHOUSE_WATCHDOG_ENABLE=0")
	executor, err := ownedcommand.NewExecutor(context.Background(), ownedcommand.ExecutorOptions{Environment: environment, TempDir: scratch})
	if err != nil {
		_ = os.Remove(scratch)
		return nil, err
	}
	stream, err := executor.StartStream(context.Background(), ownedcommand.Command{Program: bin, Args: []string{"server", "--config-file=" + cfg}})
	if err != nil {
		// No original stream was returned; executor still fences the spawn handoff.
		for executor.Close(context.Background()) != nil {
			time.Sleep(10 * time.Millisecond)
		}
		_ = os.Remove(scratch)
		return nil, internal("clickhouse server spawn: ", err)
	}
	return newOwnedSidecarProcess(liveSidecarStream{stream}, executor, func() error { return os.Remove(scratch) }, 6*time.Second)
}

func newOwnedSidecarProcess(stream sidecarStream, executor sidecarExecutor, cleanup func() error, grace time.Duration) (*ownedSidecarProcess, error) {
	p := &ownedSidecarProcess{stream: stream, executor: executor, cleanup: cleanup, grace: grace, waitDone: make(chan struct{})}
	p.alive.Store(true)
	// Each reader uses bounded scratch and discards output, matching the previous
	// /dev/null contract without unbounded output capture or a blocked native pipe.
	for _, reader := range []io.ReadCloser{stream.Output(), stream.ErrorOutput()} {
		p.readers.Add(1)
		go func(r io.ReadCloser) {
			defer p.readers.Done()
			_, _ = io.CopyBuffer(io.Discard, r, make([]byte, 32<<10))
		}(reader)
	}
	go func() { _ = stream.Wait(context.Background()); p.alive.Store(false); close(p.waitDone) }()
	if err := stream.Input().Close(); err != nil {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		stopErr := p.Stop(ctx)
		return nil, errors.Join(err, stopErr)
	}
	return p, nil
}
func (p *ownedSidecarProcess) PID() int    { return p.stream.PID() }
func (p *ownedSidecarProcess) Alive() bool { return p.alive.Load() }

// ShutdownJoined is true only after original native/group, readers, wait
// monitor and executor callbacks joined. A scratch cleanup error cannot erase
// that completed barrier, and Alive=false is never used as its substitute.
func (p *ownedSidecarProcess) ShutdownJoined() bool {
	p.stop.Lock()
	defer p.stop.Unlock()
	return p.stopped
}

// Stop is a positive original native/group, reader and monitor join barrier.
// A caller deadline requests escalation, never abandonment of a borrowed dir.
func (p *ownedSidecarProcess) Stop(ctx context.Context) error {
	p.stop.Lock()
	defer p.stop.Unlock()
	if p.stopped {
		return p.stopErr
	}
	if ctx == nil {
		ctx = context.Background()
	}
	p.alive.Store(false)
	_ = p.stream.RequestTermination()
	grace := time.NewTimer(p.grace)
	select {
	case <-p.waitDone:
	case <-ctx.Done():
	case <-grace.C:
	}
	if !grace.Stop() {
		select {
		case <-grace.C:
		default:
		}
	}
	delay := 10 * time.Millisecond
	for {
		_ = p.stream.Close(context.Background())
		if p.stream.Joined() {
			break
		}
		time.Sleep(delay)
		delay = min(2*delay, time.Second)
	}
	p.readers.Wait()
	<-p.waitDone
	for p.executor.Close(context.Background()) != nil {
		time.Sleep(delay)
	}
	if p.cleanup != nil {
		p.stopErr = p.cleanup()
	}
	p.stopped = true
	return p.stopErr
}
