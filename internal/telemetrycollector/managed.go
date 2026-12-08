package telemetrycollector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"otto/internal/processidentity"
	"otto/internal/telemetry"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

type OwnedChildIdentity struct {
	PID   processidentity.PID
	Birth processidentity.Birth
}
type CollectorRegistration struct {
	mu       sync.Mutex
	identity *OwnedChildIdentity
}

func (r *CollectorRegistration) Snapshot() *OwnedChildIdentity {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.identity == nil {
		return nil
	}
	copy := *r.identity
	return &copy
}
func (r *CollectorRegistration) set(id OwnedChildIdentity) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.identity = &id
}
func (r *CollectorRegistration) clear(id OwnedChildIdentity) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.identity != nil && *r.identity == id {
		r.identity = nil
	}
}

type ManagedRuntime struct {
	mu           sync.Mutex
	reader       processReader
	ctx          context.Context
	cancel       context.CancelFunc
	jobs         sync.WaitGroup
	closed       bool
	done         chan struct{}
	closeErr     error
	collectors   map[*Collector]struct{}
	registration CollectorRegistration
}

func NewManagedRuntime(inspector *processidentity.Inspector) (*ManagedRuntime, error) {
	if inspector == nil {
		var err error
		inspector, err = processidentity.NewInspector()
		if err != nil {
			return nil, err
		}
	}
	return newManagedRuntime(inspector), nil
}
func newManagedRuntime(reader processReader) *ManagedRuntime {
	ctx, cancel := context.WithCancel(context.Background())
	return &ManagedRuntime{reader: reader, ctx: ctx, cancel: cancel, collectors: map[*Collector]struct{}{}}
}
func (r *ManagedRuntime) Registration() *CollectorRegistration { return &r.registration }
func (r *ManagedRuntime) admit(ctx context.Context) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, nil, errors.New("managed collector runtime closed")
	}
	r.jobs.Add(1)
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	return owned, func() { stop(); cancel() }, nil
}
func (r *ManagedRuntime) Close(ctx context.Context) error {
	r.mu.Lock()
	if r.done == nil {
		r.closed = true
		r.cancel()
		r.done = make(chan struct{})
		done := r.done
		go func() {
			r.jobs.Wait()
			r.mu.Lock()
			all := make([]*Collector, 0, len(r.collectors))
			for c := range r.collectors {
				all = append(all, c)
			}
			r.mu.Unlock()
			for _, c := range all {
				r.closeErr = errors.Join(r.closeErr, c.Stop(context.Background()))
			}
			close(done)
		}()
	}
	done := r.done
	r.mu.Unlock()
	select {
	case <-done:
		return r.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (r *ManagedRuntime) identity(ctx context.Context, dir string) ([]managedIdentity, error) {
	me, err := r.reader.InspectBasic(ctx, processidentity.PID(os.Getpid()))
	if err != nil {
		return nil, err
	}
	if me == nil || me.RealUID == nil {
		return nil, errors.New("cannot verify collector process ownership")
	}
	return managedIdentities(dir, *me.RealUID)
}
func (r *ManagedRuntime) RecoverOwned(ctx context.Context, dir string) error {
	ctx, release, err := r.admit(ctx)
	if err != nil {
		return err
	}
	defer release()
	defer r.jobs.Done()
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	absolute, err = filepath.EvalSymlinks(absolute)
	if err != nil {
		return err
	}
	lock, err := acquireOwnerLock(absolute)
	if err != nil {
		return err
	}
	defer lock.Close()
	return r.recoverUnlocked(context.WithoutCancel(ctx), absolute)
}
func (r *ManagedRuntime) recoverUnlocked(ctx context.Context, dir string) error {
	ids, err := r.identity(ctx, dir)
	if err != nil {
		return err
	}
	return recoverCandidates(ctx, r.reader, ids)
}

type CollectorEndpoints struct{ OTLP, Health, Metrics string }
type Collector struct {
	runtime   *ManagedRuntime
	cmd       *exec.Cmd
	mu        sync.Mutex
	exited    bool
	waitErr   error
	waitDone  chan struct{}
	stopOnce  sync.Once
	stopDone  chan struct{}
	stopErr   error
	lock, log *os.File
	rotator   *logRotator
	identity  *OwnedChildIdentity
	endpoints CollectorEndpoints
}

func (c *Collector) Endpoints() CollectorEndpoints { return c.endpoints }
func (c *Collector) Identity() *OwnedChildIdentity {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.identity == nil {
		return nil
	}
	copy := *c.identity
	return &copy
}
func (c *Collector) Alive() bool { c.mu.Lock(); defer c.mu.Unlock(); return !c.exited }
func (c *Collector) wait() {
	err := processidentity.WaitChildUnreaped(processidentity.PID(c.cmd.Process.Pid))
	c.mu.Lock()
	if err != nil {
		_ = c.cmd.Process.Kill()
	}
	c.exited = true
	c.mu.Unlock()
	waitErr := c.cmd.Wait()
	c.mu.Lock()
	if err != nil {
		c.waitErr = err
	} else {
		c.waitErr = waitErr
	}
	id := c.identity
	c.mu.Unlock()
	if id != nil {
		c.runtime.registration.clear(*id)
	}
	close(c.waitDone)
}

// A cancelled/timed Stop retains the child/lock/cleanup owner. Only Stop nil
// confirms joined cleanup; the usage lease must remain until then.
func (c *Collector) Stop(ctx context.Context) error {
	c.stopOnce.Do(func() {
		go func() {
			c.mu.Lock()
			if !c.exited {
				if err := c.cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
					c.stopErr = err
				}
			}
			c.mu.Unlock()
			timer := time.NewTimer(5 * time.Second)
			select {
			case <-c.waitDone:
				timer.Stop()
			case <-timer.C:
				c.mu.Lock()
				if !c.exited {
					if err := c.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
						c.stopErr = err
					}
				}
				c.mu.Unlock()
				<-c.waitDone
			}
			if c.rotator != nil {
				_ = c.rotator.Close(context.Background())
			}
			c.mu.Lock()
			id := c.identity
			c.mu.Unlock()
			if id != nil {
				c.runtime.registration.clear(*id)
			}
			if c.log != nil {
				if err := c.log.Close(); err != nil {
					c.stopErr = errors.Join(c.stopErr, err)
				}
			}
			if c.lock != nil {
				if err := c.lock.Close(); err != nil {
					c.stopErr = errors.Join(c.stopErr, err)
				}
			}
			c.runtime.mu.Lock()
			delete(c.runtime.collectors, c)
			c.runtime.mu.Unlock()
			close(c.stopDone)
		}()
	})
	select {
	case <-c.stopDone:
		return c.stopErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
func portNumber() (uint16, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	return uint16(listener.Addr().(*net.TCPAddr).Port), nil
}
func (r *ManagedRuntime) StartManaged(ctx context.Context, dir, clickhouse string, config telemetry.Config, recover bool) (result *Collector, err error) {
	ctx, release, err := r.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	defer r.jobs.Done()
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if _, err := localClient(clickhouse); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	absolute, err = filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, err
	}
	lock, err := acquireOwnerLock(absolute)
	if err != nil {
		return nil, err
	}
	var c *Collector
	defer func() {
		if err != nil {
			if c != nil {
				if cleanupErr := c.Stop(context.Background()); cleanupErr != nil {
					result = c // Keep failed cleanup reachable by a caller retaining its lease.
					err = errors.Join(err, cleanupErr)
				}
			} else {
				_ = lock.Close()
			}
		}
	}()
	if recover {
		if err = r.recoverUnlocked(context.WithoutCancel(ctx), absolute); err != nil {
			return nil, err
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	bin, err := installManaged(ctx, absolute)
	if err != nil {
		return nil, err
	}
	if recover {
		if err = r.recoverUnlocked(context.WithoutCancel(ctx), absolute); err != nil {
			return nil, err
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	otlp, err := portNumber()
	if err != nil {
		return nil, err
	}
	health, err := portNumber()
	if err != nil {
		return nil, err
	}
	metrics, err := portNumber()
	if err != nil {
		return nil, err
	}
	body, err := collectorConfiguration(clickhouse, config, otlp, health, metrics)
	if err != nil {
		return nil, err
	}
	configPath := filepath.Join(absolute, "collector.json")
	file, err := openOwnedFile(configPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	_, writeErr := file.Write(body)
	if closeErr := file.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return nil, writeErr
	}
	log, err := openCollectorLog(absolute)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, "--config", configPath)
	cmd.Env = append(os.Environ(), "GOMAXPROCS=2", "GOMEMLIMIT=160MiB")
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = log
	if err = cmd.Start(); err != nil {
		log.Close()
		return nil, fmt.Errorf("start telemetry collector: %w", err)
	}
	c = &Collector{runtime: r, cmd: cmd, waitDone: make(chan struct{}), stopDone: make(chan struct{}), lock: lock, log: log, rotator: startLogRotator(filepath.Join(absolute, "collector.log")), endpoints: CollectorEndpoints{fmt.Sprintf("http://127.0.0.1:%d", otlp), fmt.Sprintf("http://127.0.0.1:%d", health), fmt.Sprintf("http://127.0.0.1:%d/metrics", metrics)}}
	r.mu.Lock()
	r.collectors[c] = struct{}{}
	r.mu.Unlock()
	go c.wait()
	basic, err := r.reader.InspectBasic(ctx, processidentity.PID(cmd.Process.Pid))
	if err != nil {
		return nil, err
	}
	if basic == nil {
		return nil, errors.New("collector exited before readiness; verify the local ClickHouse engine is available")
	}
	c.mu.Lock()
	c.identity = &OwnedChildIdentity{basic.PID, basic.Birth}
	id := *c.identity
	if !c.exited {
		r.registration.set(id)
	}
	c.mu.Unlock()
	client, err := localClient(c.endpoints.Health)
	if err != nil {
		return nil, err
	}
	client.Timeout = time.Second
	defer client.CloseIdleConnections()
	for range 60 {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if !c.Alive() {
			return nil, errors.New("collector exited before readiness; verify the local ClickHouse engine is available")
		}
		request, requestErr := http.NewRequestWithContext(ctx, "GET", c.endpoints.Health, nil)
		if requestErr != nil {
			return nil, requestErr
		}
		response, requestErr := client.Do(request)
		if requestErr == nil {
			_, _ = io.Copy(io.Discard, response.Body)
			response.Body.Close()
			if response.StatusCode >= 200 && response.StatusCode < 300 {
				return c, nil
			}
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, errors.New("collector readiness timed out")
}

// Cleanup fences are distinct from historical I/O diagnostics returned by Stop
// or Close. Channels close only after all accepted work and resources join.
func (c *Collector) cleanupJoined() bool {
	select {
	case <-c.stopDone:
		return true
	default:
		return false
	}
}
func (r *ManagedRuntime) cleanupJoined() bool {
	r.mu.Lock()
	done := r.done
	r.mu.Unlock()
	if done == nil {
		return false
	}
	select {
	case <-done:
		return true
	default:
		return false
	}
}
