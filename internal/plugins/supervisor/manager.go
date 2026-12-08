// Package supervisor installs and supervises language-neutral Otto plugins.
// Callers supply the registry and directories; no user profile is discovered.
package supervisor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"otto/internal/core"
	"otto/internal/plugins/protocol"
)

type Registry interface {
	List(context.Context) ([]protocol.Record, error)
	Get(context.Context, string) (*protocol.Record, error)
	Upsert(context.Context, protocol.Record) (protocol.Record, error)
	SetEnabled(context.Context, string, bool) error
	Delete(context.Context, string) error
}

type Command struct {
	Argv           []string
	Dir            string
	Env            []string
	Stdout, Stderr io.Writer
}
type Child interface {
	Wait() error
	Kill() error
}
type Launcher interface {
	Start(context.Context, Command) (Child, error)
}
type Dependencies struct {
	Launcher     Launcher
	AllocatePort func() (int, error)
	Probe        func(context.Context, string) error
	Pause        func(context.Context, time.Duration) error
	Environ      func() []string
	NewToken     func() string
	Now          func() time.Time
	Clone        func(context.Context, string, string) error
	// Output sinks default to inherited daemon stdout/stderr alongside bounded tails.
	Stdout, Stderr io.Writer
}
type Config struct {
	PluginsHome, DataDir, HostAPI string
	LogLimit                      int
}

type running struct {
	child      Child
	port       int
	generation uint64
	done       chan struct{}
	err        error
}
type Manager struct {
	cfg              Config
	repo             Registry
	deps             Dependencies
	lifecycle        sync.Mutex
	mu               sync.Mutex
	active           map[string]*running
	leases           map[*running]string
	lastErrors       map[string]string
	logs             map[string]*tail
	generation       uint64
	closed           bool
	closeAttempt     *pluginCloseAttempt
	shutdown         context.Context
	cancel           context.CancelFunc
	cloneExecutor    pluginCloneExecutor
	cloneEnvironment []string
}

func New(cfg Config, repo Registry, deps Dependencies) (*Manager, error) {
	if repo == nil {
		return nil, errors.New("plugins: registry is required")
	}
	if cfg.PluginsHome == "" || cfg.DataDir == "" || cfg.HostAPI == "" {
		return nil, errors.New("plugins: explicit home, data directory and host API are required")
	}
	if cfg.LogLimit <= 0 {
		cfg.LogLimit = 64 * 1024
	}
	if deps.Launcher == nil {
		deps.Launcher = ExecLauncher{}
	}
	if deps.AllocatePort == nil {
		deps.AllocatePort = freePort
	}
	if deps.Probe == nil {
		client := &http.Client{Timeout: 500 * time.Millisecond}
		deps.Probe = func(ctx context.Context, url string) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				return err
			}
			resp, err := client.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return fmt.Errorf("health status %d", resp.StatusCode)
			}
			return nil
		}
	}
	if deps.Pause == nil {
		deps.Pause = func(ctx context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		}
	}
	if deps.Stdout == nil {
		deps.Stdout = os.Stdout
	}
	if deps.Stderr == nil {
		deps.Stderr = os.Stderr
	}
	if deps.Environ == nil {
		deps.Environ = os.Environ
	}
	if deps.NewToken == nil {
		deps.NewToken = core.NewID
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	shutdown, cancel := context.WithCancel(context.Background())
	manager := &Manager{cfg: cfg, repo: repo, deps: deps, active: map[string]*running{}, leases: map[*running]string{}, lastErrors: map[string]string{}, logs: map[string]*tail{}, shutdown: shutdown, cancel: cancel}
	if manager.deps.Clone == nil {
		manager.cloneEnvironment = append([]string{}, deps.Environ()...)
		manager.deps.Clone = manager.cloneRepository
	}
	return manager, nil
}

func (m *Manager) Registry() Registry { return m.repo }
func (m *Manager) Port(slug string) (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.active[slug]
	if !ok {
		return 0, false
	}
	return p.port, true
}
func (m *Manager) Runtime(slug string) (bool, *string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.active[slug]; ok {
		return true, nil
	}
	cause, ok := m.lastErrors[slug]
	if !ok {
		return false, nil
	}
	return false, &cause
}
func (m *Manager) Logs(slug string) string {
	m.mu.Lock()
	log := m.logs[slug]
	m.mu.Unlock()
	if log == nil {
		return ""
	}
	return log.String()
}
func (m *Manager) setError(slug string, err error) {
	m.mu.Lock()
	m.lastErrors[slug] = err.Error()
	m.mu.Unlock()
}
func (m *Manager) checkOpen() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.shutdown.Err() != nil {
		return errors.New("plugin supervisor is closed")
	}
	return nil
}

func (m *Manager) Enable(ctx context.Context, slug string) (protocol.Record, error) {
	m.lifecycle.Lock()
	defer m.lifecycle.Unlock()
	if err := m.checkOpen(); err != nil {
		return protocol.Record{}, err
	}
	p, err := m.repo.Get(ctx, slug)
	if err != nil {
		return protocol.Record{}, err
	}
	if p == nil {
		return protocol.Record{}, core.Error{Kind: core.NotFound, Detail: "plugin " + slug}
	}
	if err = m.repo.SetEnabled(ctx, slug, true); err != nil {
		return protocol.Record{}, err
	}
	p.Enabled = true
	if err = m.start(ctx, *p); err != nil {
		m.setError(slug, err)
		rollback := m.repo.SetEnabled(context.WithoutCancel(ctx), slug, false)
		return protocol.Record{}, errors.Join(err, rollback)
	}
	return *p, nil
}

// StartEnabled is best-effort post-listen boot recovery, not a restart loop.
func (m *Manager) StartEnabled(ctx context.Context) map[string]error {
	m.lifecycle.Lock()
	defer m.lifecycle.Unlock()
	failures := map[string]error{}
	if err := m.checkOpen(); err != nil {
		failures[""] = err
		return failures
	}
	rows, err := m.repo.List(ctx)
	if err != nil {
		failures[""] = err
		return failures
	}
	for _, p := range rows {
		if !p.Enabled {
			continue
		}
		if err := m.start(ctx, p); err != nil {
			m.setError(p.Slug, err)
			failures[p.Slug] = err
		}
	}
	return failures
}

func (m *Manager) start(ctx context.Context, p protocol.Record) error {
	if !protocol.ValidSlug(p.Slug) {
		return fmt.Errorf("invalid slug %q", p.Slug)
	}
	if len(p.Exec) == 0 {
		return errors.New("plugin exec must not be empty")
	}
	if err := m.stop(ctx, p.Slug); err != nil {
		return err
	}
	readyCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopShutdown := context.AfterFunc(m.shutdown, cancel)
	defer stopShutdown()
	if err := readyCtx.Err(); err != nil {
		return err
	}
	port, err := m.deps.AllocatePort()
	if err != nil {
		return err
	}
	dir := filepath.Join(m.cfg.DataDir, "plugins", p.Slug)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	env, err := (protocol.Environment{Slug: p.Slug, Port: port, Token: p.Token, HostAPI: m.cfg.HostAPI, DataDir: dir}).Apply(m.deps.Environ())
	if err != nil {
		return err
	}
	log := &tail{limit: m.cfg.LogLimit}
	m.mu.Lock()
	m.logs[p.Slug] = log
	m.generation++
	generation := m.generation
	m.mu.Unlock()
	command := Command{Argv: append([]string(nil), p.Exec...), Dir: p.Source, Env: env, Stdout: withSink(log, m.deps.Stdout), Stderr: withSink(log, m.deps.Stderr)}
	child, err := m.deps.Launcher.Start(readyCtx, command)
	if err != nil {
		return fmt.Errorf("spawn %q: %w", p.Exec, err)
	}
	live := &running{child: child, port: port, generation: generation, done: make(chan struct{})}
	m.mu.Lock()
	m.leases[live] = p.Slug
	m.mu.Unlock()
	go func() {
		err := child.Wait()
		m.mu.Lock()
		live.err = err
		if !unprovedOwnership(err) {
			delete(m.leases, live)
		}
		if current, ok := m.active[p.Slug]; ok && current.generation == live.generation {
			delete(m.active, p.Slug)
			cause := "the service exited unexpectedly"
			if err != nil {
				cause += " (" + err.Error() + ")"
			} else {
				cause += " (exit status 0)"
			}
			m.lastErrors[p.Slug] = cause
		}
		close(live.done)
		m.mu.Unlock()
	}()
	cleanup := func() error { return m.stop(context.Background(), p.Slug) }
	health := p.Health
	if health == "" {
		health = "/health"
	}
	url := "http://127.0.0.1:" + strconv.Itoa(port) + health
	for i := 0; i < 20; i++ {
		select {
		case <-readyCtx.Done():
			return errors.Join(readyCtx.Err(), cleanup())
		case <-live.done:
			return startupExit(p.Slug, live.err)
		default:
		}
		probeCtx, probeCancel := context.WithTimeout(readyCtx, 500*time.Millisecond)
		err := m.deps.Probe(probeCtx, url)
		probeCancel()
		if err == nil {
			break
		}
		if err := m.deps.Pause(readyCtx, 150*time.Millisecond); err != nil {
			return errors.Join(err, cleanup())
		}
	}
	m.mu.Lock()
	select {
	case <-live.done:
		m.mu.Unlock()
		return startupExit(p.Slug, live.err)
	default:
	}
	if err := readyCtx.Err(); err != nil {
		m.mu.Unlock()
		return errors.Join(err, cleanup())
	}
	m.active[p.Slug] = live
	delete(m.lastErrors, p.Slug)
	m.mu.Unlock()
	return nil
}
func startupExit(slug string, err error) error {
	if err == nil {
		return fmt.Errorf("plugin %q exited during startup: exit status 0", slug)
	}
	return fmt.Errorf("plugin %q exited during startup: %w", slug, err)
}

type ownershipFailure interface{ UnprovedChildOwnership() }

func unprovedOwnership(e error) bool { var marker ownershipFailure; return errors.As(e, &marker) }
func (m *Manager) stop(ctx context.Context, slug string) error {
	m.mu.Lock()
	delete(m.active, slug)
	var leases []*running
	for live, s := range m.leases {
		if s == slug {
			leases = append(leases, live)
		}
	}
	m.mu.Unlock()
	var failures []error
	for _, live := range leases {
		killErr := live.child.Kill()
		select {
		case <-live.done:
		case <-ctx.Done():
			failures = append(failures, errors.Join(killErr, ctx.Err()))
			continue
		}
		m.mu.Lock()
		e := live.err
		m.mu.Unlock()
		if unprovedOwnership(e) {
			if retry, ok := live.child.(interface{ Retire(context.Context) error }); ok {
				e = retry.Retire(ctx)
			}
			if e != nil {
				failures = append(failures, errors.Join(killErr, e))
				continue
			}
			m.mu.Lock()
			delete(m.leases, live)
			m.mu.Unlock()
		} else if killErr != nil {
			failures = append(failures, killErr)
		}
	}
	e := errors.Join(failures...)
	if e != nil {
		m.setError(slug, e)
	}
	return e
}
func (m *Manager) Stop(slug string) error {
	m.lifecycle.Lock()
	defer m.lifecycle.Unlock()
	return m.stop(context.Background(), slug)
}
func (m *Manager) Disable(ctx context.Context, slug string) error {
	m.lifecycle.Lock()
	defer m.lifecycle.Unlock()
	if err := m.checkOpen(); err != nil {
		return err
	}
	if err := m.repo.SetEnabled(ctx, slug, false); err != nil {
		return err
	}
	return m.stop(ctx, slug)
}
func (m *Manager) Remove(ctx context.Context, slug string) error {
	m.lifecycle.Lock()
	defer m.lifecycle.Unlock()
	if err := m.checkOpen(); err != nil {
		return err
	}
	if err := m.stop(ctx, slug); err != nil {
		return err
	}
	if err := m.repo.Delete(ctx, slug); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.logs, slug)
	delete(m.lastErrors, slug)
	m.mu.Unlock()
	return nil
}

type pluginCloseAttempt struct {
	done chan struct{}
	err  error
}

// CloseContext fences new starts and preserves any unproved lease for a later
// retry. The caller must keep shared borrowers alive when this returns error.
func (m *Manager) CloseContext(ctx context.Context) error {
	m.cancel()
	m.mu.Lock()
	m.closed = true
	attempt := m.closeAttempt
	if attempt != nil {
		select {
		case <-attempt.done:
			if attempt.err != nil {
				attempt = nil
			}
		default:
		}
	}
	if attempt == nil {
		attempt = &pluginCloseAttempt{done: make(chan struct{})}
		m.closeAttempt = attempt
		go func(attempt *pluginCloseAttempt) {
			m.lifecycle.Lock()
			defer m.lifecycle.Unlock()
			m.mu.Lock()
			slugs := map[string]bool{}
			for _, slug := range m.leases {
				slugs[slug] = true
			}
			m.mu.Unlock()
			var failures []error
			for slug := range slugs {
				if e := m.stop(context.Background(), slug); e != nil {
					failures = append(failures, e)
				}
			}
			if m.cloneExecutor != nil {
				if e := m.cloneExecutor.Close(context.Background()); e != nil {
					failures = append(failures, e)
				}
			}
			m.mu.Lock()
			attempt.err = errors.Join(failures...)
			close(attempt.done)
			m.mu.Unlock()
		}(attempt)
	}
	m.mu.Unlock()
	select {
	case <-attempt.done:
		return attempt.err
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (m *Manager) Close() { _ = m.CloseContext(context.Background()) }
func freePort() (int, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	return port, listener.Close()
}
