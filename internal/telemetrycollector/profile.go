package telemetrycollector

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"otto/internal/telemetry"
	"runtime"
	"strconv"
	"time"
	"unicode/utf8"
)

type profileSetupBarrier struct {
	arrived chan struct{}
	resume  chan struct{}
}

// Profile owns the actual sample child and temporary raw artifact. Close joins
// its admitted work, including kill/reap after cancellation; raw stacks never
// leave this local operation or enter an error/log payload.
func (s *Service) Profile(ctx context.Context) (telemetry.NativeProfile, error) {
	empty := telemetry.NativeProfile{}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if !s.beginJob() {
		return empty, errors.New("telemetry collector closed")
	}
	defer s.endJob()
	if !s.profileMu.TryLock() {
		return empty, errors.New("a native profile is already running")
	}
	defer s.profileMu.Unlock()
	s.mu.Lock()
	cfg, revision, epoch := s.config, s.revision, s.profileEpoch
	s.mu.Unlock()
	if !cfg.Enabled || !cfg.NativeProfiling {
		return empty, errors.New("enable telemetry and native profiling first")
	}
	if runtime.GOOS != "darwin" {
		return empty, errors.New("native profiles are supported on macOS only")
	}
	now := time.Now().Unix()
	if s.lastProfile > 0 && max(int64(0), now-s.lastProfile) < 60 {
		return empty, errors.New("wait 60 seconds between profiles")
	}
	s.lastProfile = now
	owned, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.stopContext, cancel)
	defer stop()
	revoke := context.AfterFunc(epoch, cancel)
	defer revoke()
	if hook := s.profileSetup; hook != nil {
		close(hook.arrived)
		<-hook.resume
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return empty, err
	}
	info, err := os.Lstat(s.dir)
	if err != nil {
		return empty, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return empty, errors.New("telemetry state directory is not owned regular directory")
	}
	if err = os.Chmod(s.dir, 0700); err != nil {
		return empty, err
	}
	raw, err := os.CreateTemp(s.dir, "native-profile-*")
	if err != nil {
		return empty, err
	}
	path := raw.Name()
	defer os.Remove(path)
	if err = raw.Close(); err != nil {
		return empty, err
	}
	s.profileLaunch.Lock()
	s.mu.Lock()
	valid := !s.closed && s.config.Enabled && s.config.NativeProfiling && s.revision == revision
	s.mu.Unlock()
	if !valid {
		s.profileLaunch.Unlock()
		return empty, errors.New("profiling was disabled during setup")
	}
	if err = owned.Err(); err != nil {
		s.profileLaunch.Unlock()
		return empty, err
	}
	command := exec.Command("/usr/bin/sample", strconv.Itoa(os.Getpid()), "3", "10", "-file", path)
	err = command.Start()
	s.profileLaunch.Unlock()
	if err != nil {
		return empty, err
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	var waitErr error
	select {
	case waitErr = <-done:
	case <-owned.Done():
		_ = command.Process.Kill()
		<-done
		return empty, errors.New("native sampling failed or timed out")
	case <-timer.C:
		_ = command.Process.Kill()
		<-done
		return empty, errors.New("native sampling failed or timed out")
	}
	if waitErr != nil || owned.Err() != nil {
		return empty, errors.New("native sampling failed or timed out")
	}
	file, err := os.Open(path)
	if err != nil {
		return empty, err
	}
	contents, readErr := io.ReadAll(io.LimitReader(file, 2*1024*1024+1))
	closeErr := file.Close()
	if err = errors.Join(readErr, closeErr); err != nil {
		return empty, err
	}
	if len(contents) > 2*1024*1024 {
		contents = nil
	}
	if !utf8.Valid(contents) {
		return empty, errors.New("native sample is not valid UTF-8")
	}
	s.mu.Lock()
	valid = !s.closed && s.config.Enabled && s.config.NativeProfiling && s.revision == revision
	s.mu.Unlock()
	if !valid {
		return empty, errors.New("profiling was disabled during capture")
	}
	profile := telemetry.NativeProfile{CapturedAt: now, DurationSeconds: 3, Format: "macos-sampled-stacks", Frames: sanitizeProfile(string(contents))}
	if len(profile.Frames) == 0 {
		return empty, errors.New("native sampler returned no usable function frames")
	}
	s.analysisMu.Lock()
	defer s.analysisMu.Unlock()
	s.profileLaunch.Lock()
	defer s.profileLaunch.Unlock()
	s.mu.Lock()
	valid = !s.closed && s.config.Enabled && s.config.NativeProfiling && s.revision == revision
	if valid {
		saved := profile
		saved.Frames = append([]string{}, profile.Frames...)
		s.persisted.LatestProfile = &saved
	}
	s.mu.Unlock()
	if !valid {
		return empty, errors.New("profiling was disabled before saving")
	}
	if err = s.savePersisted(); err != nil {
		return empty, err
	}
	s.Record(telemetry.NewSpanRecord("native.profile", "daemon", 3000))
	s.pushLog(otlpProfile(profile))
	return profile, nil
}
