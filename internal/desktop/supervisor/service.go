// Package supervisor implements the installed daemon's source launchd lifecycle.
// It selects no default profile/job and is not mounted by the development app.
package supervisor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"otto/internal/desktop/bridge"
	"otto/internal/processidentity"
)

type Artifact struct {
	Source, Path, SHA256 string
	Mode                 fs.FileMode
}
type Clock interface {
	Now() time.Time
	Sleep(context.Context, time.Duration) error
}
type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }
func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type ProcessInspector interface {
	InspectBasic(context.Context, processidentity.PID) (*processidentity.Basic, error)
}
type Options struct {
	Home, DataDir, LogDir, Label, APIOrigin, AppVersion string
	UID                                                 uint32
	Artifacts                                           []Artifact
	Peer                                                *PeerDeployment
	DistributionSeed                                    *DistributionSeed
	LookupEnv                                           func(string) (string, bool)
	Commands                                            CommandRunner
	Clock                                               Clock
	Publish                                             func(context.Context, bridge.DaemonReport) error
	Inspector                                           ProcessInspector
}
type coordinator struct {
	gate     chan struct{}
	ensuring atomic.Bool
	mu       sync.Mutex
	last     *bridge.DaemonReport
}

var coordinators = struct {
	sync.Mutex
	items map[string]*coordinator
}{items: map[string]*coordinator{}}

type Service struct {
	options     Options
	ctx         context.Context
	cancel      context.CancelFunc
	health      *HealthClient
	commands    CommandRunner
	clock       Clock
	coord       *coordinator
	set         artifactSet
	mu          sync.Mutex
	closed      bool
	work        sync.WaitGroup
	closeOnce   sync.Once
	joined      chan struct{}
	observation *processidentity.Basic
}

var _ bridge.DaemonService = (*Service)(nil)
var ErrClosed = errors.New("installed supervisor is closed")

func New(parent context.Context, o Options) (*Service, error) {
	if parent == nil || o.Publish == nil || o.AppVersion == "" || !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`).MatchString(o.Label) {
		return nil, errors.New("supervisor requires explicit lifetime, identity, version and event publisher")
	}
	for _, path := range []string{o.Home, o.DataDir, o.LogDir} {
		if path == "" || !filepath.IsAbs(path) {
			return nil, errors.New("supervisor paths must be explicit absolute paths")
		}
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	set, err := validateArtifacts(o.Artifacts)
	if err != nil {
		return nil, err
	}
	if err = preparePeer(o, &set); err != nil {
		return nil, err
	}
	if o.Peer != nil {
		copied := *o.Peer
		o.Peer = &copied
	}
	if o.DistributionSeed != nil {
		if err := o.DistributionSeed.Validate(); err != nil {
			return nil, err
		}
		copied := *o.DistributionSeed
		o.DistributionSeed = &copied
	}
	health, err := NewHealthClient(o.APIOrigin)
	if err != nil {
		return nil, err
	}
	commands := o.Commands
	if commands == nil {
		commands, err = newNativeCommands(o.UID, o.Label, plistPath(o))
		if err != nil {
			health.CloseIdleConnections()
			return nil, err
		}
	}
	if o.Clock == nil {
		o.Clock = realClock{}
	}
	if o.Inspector == nil {
		o.Inspector, _ = processidentity.NewInspector()
	}
	// Keep caller-owned slices immutable even if a fixture/host later prepares a
	// second deployment. Artifact file bytes are reverified at install time.
	o.Artifacts = append([]Artifact(nil), o.Artifacts...)
	ctx, cancel := context.WithCancel(parent)
	key := fmt.Sprintf("%d/%s/%s", o.UID, o.Label, filepath.Clean(o.DataDir))
	coordinators.Lock()
	coord := coordinators.items[key]
	if coord == nil {
		coord = &coordinator{gate: make(chan struct{}, 1)}
		coordinators.items[key] = coord
	}
	coordinators.Unlock()
	return &Service{options: o, ctx: ctx, cancel: cancel, health: health, commands: commands, clock: o.Clock, coord: coord, set: set, joined: make(chan struct{})}, nil
}
func (s *Service) admit(ctx context.Context) (context.Context, func(), error) {
	if ctx == nil {
		return nil, nil, errors.New("nil request context")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return nil, nil, ErrClosed
	}
	s.work.Add(1)
	owned, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	stop := context.AfterFunc(s.ctx, func() { cancel(); close(done) })
	return owned, func() {
		if !stop() {
			<-done
		}
		cancel()
		s.work.Done()
	}, nil
}
func (s *Service) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("nil close context")
	}
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.cancel()
		s.mu.Unlock()
		go func() { s.work.Wait(); s.health.CloseIdleConnections(); close(s.joined) }()
	})
	select {
	case <-s.joined:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) lock(ctx context.Context) (func(), error) {
	select {
	case s.coord.gate <- struct{}{}:
		return func() { <-s.coord.gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (s *Service) target() string { return fmt.Sprintf("gui/%d/%s", s.options.UID, s.options.Label) }
func (s *Service) domain() string { return fmt.Sprintf("gui/%d", s.options.UID) }
func (s *Service) loaded(ctx context.Context) bool {
	result, err := s.commands.Run(ctx, "print", s.target())
	// Optional observation is diagnostic only: no PID/name/version grants signal
	// authority. All daemon effects target the explicitly captured launchd job.
	if err == nil && result.Success && s.options.Inspector != nil {
		for _, line := range strings.Split(result.Stdout, "\n") {
			parts := strings.Fields(line)
			if len(parts) == 3 && parts[0] == "pid" && parts[1] == "=" {
				if n, e := strconv.ParseUint(parts[2], 10, 32); e == nil {
					observed, _ := s.options.Inspector.InspectBasic(ctx, processidentity.PID(n))
					s.mu.Lock()
					s.observation = observed
					s.mu.Unlock()
				}
			}
		}
	}
	return err == nil && result.Success
}
func (s *Service) status(ctx context.Context) bridge.DaemonReport {
	healthy := s.health.Health(ctx)
	detail := ""
	if !healthy {
		s.coord.mu.Lock()
		if s.coord.last != nil && !s.coord.last.Healthy {
			detail = s.coord.last.Detail
		}
		s.coord.mu.Unlock()
	}
	_, err := os.Stat(rawJoin(s.options.DataDir, "bin/ottod"))
	return bridge.DaemonReport{Healthy: healthy, Installed: err == nil, DaemonVersion: s.health.Version(ctx), AppVersion: s.options.AppVersion, Detail: detail}
}
func (s *Service) DaemonStatus(ctx context.Context) (bridge.DaemonReport, error) {
	ctx, release, err := s.admit(ctx)
	if err != nil {
		return bridge.DaemonReport{}, err
	}
	defer release()
	report := s.status(ctx)
	return report, ctx.Err()
}
func (s *Service) publish(ctx context.Context, r bridge.DaemonReport) {
	s.coord.mu.Lock()
	copy := r
	s.coord.last = &copy
	s.coord.mu.Unlock()
	_ = s.options.Publish(ctx, r)
}
func (s *Service) DaemonStart(ctx context.Context) (bridge.DaemonReport, error) {
	return s.EnsureAndPublish(ctx)
}
func (s *Service) EnsureAndPublish(ctx context.Context) (bridge.DaemonReport, error) {
	ctx, release, err := s.admit(ctx)
	if err != nil {
		return bridge.DaemonReport{}, err
	}
	defer release()
	if !s.coord.ensuring.CompareAndSwap(false, true) {
		r := s.status(ctx)
		return r, ctx.Err()
	}
	defer s.coord.ensuring.Store(false)
	unlock, err := s.lock(ctx)
	if err != nil {
		return bridge.DaemonReport{}, err
	}
	defer unlock()
	r := s.ensure(ctx)
	s.publish(ctx, r)
	return r, ctx.Err()
}

type recovery int

const (
	healthy recovery = iota
	waitForBoot
	install
)

func recoveryPlan(needs bool, comparison error, isHealthy, loaded bool) recovery {
	if (comparison != nil || !needs) && isHealthy {
		return healthy
	}
	if (comparison != nil || !needs) && !isHealthy && loaded {
		return waitForBoot
	}
	return install
}
func notAnsweringDetail(waited time.Duration) string {
	return fmt.Sprintf("daemon loaded but not answering after %d s — click Restart daemon (Otto's offline screen or the menu-bar item) to replace a wedged process; see ~/Library/Logs/Otto/ottod.log", int64(waited/time.Second))
}
func (s *Service) waitHealthy(ctx context.Context, budget time.Duration) bool {
	deadline := s.clock.Now().Add(budget)
	for {
		if s.health.Health(ctx) {
			return true
		}
		if ctx.Err() != nil || !s.clock.Now().Before(deadline) {
			return false
		}
		if s.clock.Sleep(ctx, 500*time.Millisecond) != nil {
			return false
		}
	}
}
func (s *Service) ensure(ctx context.Context) bridge.DaemonReport {
	if err := s.recoverBeforeProbe(ctx); err != nil {
		return bridge.DaemonReport{AppVersion: s.options.AppVersion, Detail: "deployment recovery failed: " + err.Error()}
	}
	needs, comparison := s.needsInstall()
	isHealthy := s.health.Health(ctx)
	loaded := false
	if !isHealthy {
		loaded = s.loaded(ctx)
	}
	report := bridge.DaemonReport{Healthy: isHealthy, AppVersion: s.options.AppVersion}
	_, exist := os.Stat(rawJoin(s.options.DataDir, "bin/ottod"))
	report.Installed = exist == nil
	switch recoveryPlan(needs, comparison, isHealthy, loaded) {
	case healthy:
		report.DaemonVersion = s.health.Version(ctx)
		report.Detail = "daemon healthy"
		if comparison != nil {
			report.Detail = "daemon healthy; update check failed: " + comparison.Error()
		}
		return report
	case waitForBoot:
		interim := report
		interim.Healthy = false
		interim.Detail = "daemon loaded — waiting for it to finish booting (up to 40 s)"
		s.publish(ctx, interim)
		report.Healthy = s.waitHealthy(ctx, 30*time.Second)
		if !report.Healthy && ctx.Err() == nil {
			_, _ = s.commands.Run(ctx, "kickstart", s.target())
			report.Healthy = s.waitHealthy(ctx, 10*time.Second)
		}
		if report.Healthy {
			report.DaemonVersion = s.health.Version(ctx)
			report.Detail = "daemon healthy (waited for boot)"
		} else {
			report.Detail = notAnsweringDetail(40 * time.Second)
		}
		return report
	}
	detail, transaction, err := s.installSet(ctx)
	if err != nil {
		report.Healthy = false
		report.Detail = "install failed: " + err.Error()
		return report
	}
	report.Detail = detail
	for range 10 {
		if s.clock.Sleep(ctx, 500*time.Millisecond) != nil {
			break
		}
		if s.health.Health(ctx) {
			report.Healthy = true
			report.Installed = true
			report.DaemonVersion = s.health.Version(ctx)
			if err := transaction.commit(); err != nil {
				report.Healthy = false
				report.Detail = "install commit failed: " + err.Error()
			}
			return report
		}
	}
	report.Healthy = false
	// Additional multi-artifact safety: preserve the source unhealthy diagnosis,
	// but restore the prior consistent set rather than leave a broken upgrade.
	recoveryCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := s.rollbackDeployment(recoveryCtx, transaction); err != nil {
		report.Detail += "; health verification failed; rollback failed: " + err.Error()
	} else {
		report.Detail += "; health verification failed; previous deployment restored"
	}
	_, exist = os.Stat(rawJoin(s.options.DataDir, "bin/ottod"))
	report.Installed = exist == nil
	return report
}
func (s *Service) DaemonInstall(ctx context.Context) (string, error) {
	ctx, release, err := s.admit(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	unlock, err := s.lock(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	detail, transaction, err := s.installSet(ctx)
	if err != nil {
		return "", err
	}
	if err := transaction.commit(); err != nil {
		return "", err
	}
	return detail, nil
}
func (s *Service) DaemonRestart(ctx context.Context) (string, error) {
	ctx, release, err := s.admit(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	unlock, err := s.lock(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := s.recoverBeforeProbe(ctx); err != nil {
		return "", err
	}
	if !s.loaded(ctx) {
		detail, transaction, err := s.installSet(ctx)
		if err != nil {
			return "", err
		}
		return detail, transaction.commit()
	}
	out, err := s.commands.Run(ctx, "kickstart", "-k", s.target())
	if err != nil {
		return "", err
	}
	if !out.Success {
		return "", errors.New(out.Stderr)
	}
	return "restarted", nil
}
func originPort(origin string) string  { u, _ := url.Parse(origin); return u.Port() }
func rawJoin(base, tail string) string { return strings.TrimRight(base, "/") + "/" + tail }
func plistPath(o Options) string       { return rawJoin(o.Home, "Library/LaunchAgents/"+o.Label+".plist") }
