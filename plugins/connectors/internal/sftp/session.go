package sftp

import (
	"context"
	"errors"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Params struct {
	Host                     string
	Port                     *uint16
	User, IdentityFile, Jump *string
}
type Command struct {
	Program     string
	Args        []string
	Input       []byte
	OutputLimit int
	Stdout      io.Writer
}
type Output struct {
	Stdout, Stderr []byte
	ExitCode       int
	Status         string
}
type Runner interface {
	Run(context.Context, Command) (Output, error)
}
type Options struct {
	Params           Params
	Program, TempDir string
	Runner           Runner
	Environment      []string
	Lifecycle        context.Context
}
type Session struct {
	controlDir, controlPath string
	params                  Params
	program                 string
	runner                  Runner
	life                    context.Context
	cancel                  context.CancelFunc
	mu                      sync.Mutex
	closed                  bool
	wg                      sync.WaitGroup
	closeOnce               sync.Once
	closeDone               chan struct{}
}

func NewSession(o Options) (*Session, error) {
	if err := o.Params.validate(); err != nil {
		return nil, err
	}
	dir, e := os.MkdirTemp(o.TempDir, "otto-sftp-")
	if e != nil {
		return nil, e
	}
	if e = os.Chmod(dir, 0700); e != nil {
		os.Remove(dir)
		return nil, e
	}
	if o.Program == "" {
		o.Program = "sftp"
	}
	if o.Runner == nil {
		o.Runner = NewOSRunner(o.Environment)
	}
	if o.Lifecycle == nil {
		o.Lifecycle = context.Background()
	}
	life, cancel := context.WithCancel(o.Lifecycle)
	return &Session{controlDir: dir, controlPath: filepath.Join(dir, "ctl.sock"), params: cloneParams(o.Params), program: o.Program, runner: o.Runner, life: life, cancel: cancel, closeDone: make(chan struct{})}, nil
}
func (s *Session) target() string {
	if s.params.User != nil && *s.params.User != "" {
		return *s.params.User + "@" + s.params.Host
	}
	return s.params.Host
}
func (s *Session) BaseArgs() []string {
	args := []string{"-b", "-"}
	for _, o := range []string{"BatchMode=yes", "StrictHostKeyChecking=accept-new", "ConnectTimeout=12", "ControlMaster=auto", "ControlPath=" + s.controlPath, "ControlPersist=60s", "ServerAliveInterval=15", "ServerAliveCountMax=2"} {
		args = append(args, "-o", o)
	}
	if s.params.Port != nil {
		args = append(args, "-P", strconv.Itoa(int(*s.params.Port)))
	}
	if s.params.IdentityFile != nil && *s.params.IdentityFile != "" {
		args = append(args, "-i", *s.params.IdentityFile)
	}
	if s.params.Jump != nil && *s.params.Jump != "" {
		args = append(args, jumpArgs(*s.params.Jump, s.params.IdentityFile)...)
	}
	return append(args, "--", s.target())
}
func (s *Session) begin(parent context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed || s.life.Err() != nil {
		s.mu.Unlock()
		return nil, nil, context.Canceled
	}
	s.wg.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(s.life, cancel)
	return ctx, func() { stop(); cancel(); s.wg.Done() }, nil
}
func upstream(detail string) error { return core.Error{Kind: core.Upstream, Detail: detail} }
func (s *Session) run(ctx context.Context, batch string, timeout time.Duration, probe bool) (Output, error) {
	return s.runWithOutput(ctx, batch, timeout, probe, nil)
}

func (s *Session) runWithOutput(ctx context.Context, batch string, timeout time.Duration, probe bool, stdout io.Writer) (Output, error) {
	owned, done, e := s.begin(ctx)
	if e != nil {
		return Output{}, e
	}
	defer done()
	bounded, cancel := context.WithTimeout(owned, timeout)
	defer cancel()
	limit := 0
	if probe {
		limit = 32768
	}
	command := Command{Program: s.program, Args: s.BaseArgs(), Input: []byte(batch + "\n"), OutputLimit: limit, Stdout: stdout}
	out, e := s.runner.Run(bounded, command)
	if probe && (len(out.Stdout) > limit || len(out.Stderr) > limit || errors.Is(e, ErrOutputLimit)) {
		return Output{}, upstream("SFTP progress probe: SFTP probe output limit exceeded")
	}
	if bounded.Err() != nil {
		if owned.Err() != nil {
			return Output{}, owned.Err()
		}
		if probe {
			return Output{}, upstream("SFTP progress probe timed out")
		}
		s.resetMaster(context.Background())
		return Output{}, upstream(fmt.Sprintf("SFTP operation timed out after %ds — the connection may have dropped (sleep or network change); Otto reset it, so retry", int(timeout.Seconds())))
	}
	if e != nil {
		if errors.Is(e, errListingLimit) {
			return Output{}, e
		}
		if probe {
			return Output{}, upstream("SFTP progress probe: " + e.Error())
		}
		return Output{}, upstream("failed to start sftp: " + e.Error())
	}
	if out.ExitCode != 0 {
		if probe {
			for _, line := range strings.Split(lossyUTF8(out.Stderr), "\n") {
				if strings.TrimSpace(line) != "" {
					return Output{}, upstream(line)
				}
			}
			return Output{}, upstream("SFTP progress probe failed")
		}
		line, hint := diagnoseSSH(lossyUTF8(out.Stderr))
		if line == "" {
			line = "sftp exited with " + out.Status
		}
		if hint != nil {
			line += " — " + *hint
		}
		return Output{}, upstream(line)
	}
	return out, nil
}
func (s *Session) resetMaster(ctx context.Context) {
	if _, e := os.Stat(s.controlPath); e != nil {
		return
	}
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	s.runner.Run(bounded, Command{Program: "ssh", Args: []string{"-o", "ControlPath=" + s.controlPath, "-O", "exit", "--", s.target()}})
	os.Remove(s.controlPath)
}
func (s *Session) ResetMaster(ctx context.Context) { s.resetMaster(ctx) }
func (s *Session) Close(ctx context.Context) error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.cancel()
		s.mu.Unlock()
		go func() {
			s.wg.Wait()
			s.resetMaster(context.Background())
			os.RemoveAll(s.controlDir)
			close(s.closeDone)
		}()
	})
	select {
	case <-s.closeDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Session) Pwd(ctx context.Context) (string, error) {
	out, e := s.run(ctx, "pwd", time.Minute, false)
	if e != nil {
		return "", e
	}
	path := parsePWD(lossyUTF8(out.Stdout))
	if path == "" {
		return "", upstream("could not resolve remote working directory")
	}
	return path, nil
}
func (s *Session) ListCapped(ctx context.Context, path string, max int) ([]Entry, bool, error) {
	q, e := quotePath(path)
	if e != nil {
		return nil, false, e
	}
	listing := listingWriter{max: max, entries: []Entry{}}
	_, e = s.runWithOutput(ctx, "cd "+q+"\nls -la", time.Minute, false, &listing)
	if e == nil {
		e = listing.finish()
	}
	if errors.Is(e, errListingLimit) {
		return listing.entries, true, nil
	}
	if e != nil {
		return nil, false, e
	}
	return listing.entries, false, nil
}
func (s *Session) operation(ctx context.Context, verb string, timeout time.Duration, paths ...string) error {
	batch := verb
	for _, path := range paths {
		q, e := quotePath(path)
		if e != nil {
			return e
		}
		batch += " " + q
	}
	_, e := s.run(ctx, batch, timeout, false)
	return e
}
func (s *Session) Upload(ctx context.Context, local, remote string) error {
	return s.operation(ctx, "put", 10*time.Minute, local, remote)
}
func (s *Session) Download(ctx context.Context, remote, local string) error {
	return s.operation(ctx, "get", 10*time.Minute, remote, local)
}
func (s *Session) Rename(ctx context.Context, from, to string) error {
	return s.operation(ctx, "rename", time.Minute, from, to)
}

// PublishNoReplace links the staged file at an unused destination. Servers
// missing the OpenSSH hardlink extension fail without replacing the target.
// The caller owns the staging file and removes it after publication.
func (s *Session) PublishNoReplace(ctx context.Context, from, to string) error {
	return s.operation(ctx, "ln", time.Minute, from, to)
}
func (s *Session) Mkdir(ctx context.Context, path string) error {
	return s.operation(ctx, "mkdir", time.Minute, path)
}
func (s *Session) Remove(ctx context.Context, path string) error {
	return s.operation(ctx, "rm", time.Minute, path)
}
func (s *Session) Rmdir(ctx context.Context, path string) error {
	return s.operation(ctx, "rmdir", time.Minute, path)
}

func (s *Session) Exists(ctx context.Context, path string) (bool, error) {
	command, err := fileProbeCommand(path)
	if err != nil {
		return false, err
	}
	_, err = s.run(ctx, command, time.Minute, false)
	if err == nil {
		return true, nil
	}
	var problem core.Error
	if errors.As(err, &problem) && problem.Kind == core.Upstream {
		message := strings.ToLower(problem.Detail)
		if strings.Contains(message, "not found") || strings.Contains(message, "no such file") {
			return false, nil
		}
	}
	return false, err
}
func (s *Session) FileSize(ctx context.Context, path string) (uint64, error) {
	cmd, e := fileProbeCommand(path)
	if e != nil {
		return 0, e
	}
	out, e := s.run(ctx, cmd, 500*time.Millisecond, true)
	if e != nil {
		return 0, e
	}
	n, ok := parseFileSize(lossyUTF8(out.Stdout), path)
	if !ok {
		return 0, upstream("SFTP file size unavailable or ambiguous")
	}
	return n, nil
}
func (s *Session) DownloadPrefix(ctx context.Context, remote, local string, cap uint64) (bool, error) {
	owned, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Download(owned, remote, local) }()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	over := func() bool { v, e := os.Stat(local); return e == nil && v.Size() >= 0 && uint64(v.Size()) > cap }
	for {
		select {
		case e := <-done:
			if e != nil {
				return false, e
			}
			return over(), nil
		case <-tick.C:
			if over() {
				cancel()
				<-done
				if err := ctx.Err(); err != nil {
					return false, err
				}
				return true, nil
			}
		case <-ctx.Done():
			cancel()
			<-done
			return false, ctx.Err()
		}
	}
}
