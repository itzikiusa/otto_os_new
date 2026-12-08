package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"otto/internal/chronotime"
	"otto/internal/events"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

type InstallState string

const (
	Idle    InstallState = "idle"
	Running InstallState = "running"
	Done    InstallState = "done"
	Failed  InstallState = "failed"
)

func (s InstallState) String() string { return string(s) }

type InstallJob struct {
	Tool       string           `json:"tool"`
	State      InstallState     `json:"state"`
	LogTail    string           `json:"log_tail"`
	StartedAt  *chronotime.Time `json:"started_at,omitempty"`
	FinishedAt *chronotime.Time `json:"finished_at,omitempty"`
	Error      *string          `json:"error,omitempty"`
}
type Status struct {
	Installed bool       `json:"installed"`
	Version   *string    `json:"version"`
	Path      *string    `json:"path"`
	Install   InstallJob `json:"install"`
}
type InstallerOptions struct {
	Paths       Paths
	Events      *events.Bus
	Context     context.Context
	StepTimeout time.Duration
}
type Installer struct {
	options InstallerOptions
	mu      sync.Mutex
	job     InstallJob
	ctx     context.Context
	cancel  context.CancelFunc
	closed  bool
	wg      sync.WaitGroup
	cache   *VersionCache
}

func NewInstaller(o InstallerOptions) (*Installer, error) {
	if o.Events == nil {
		return nil, errors.New("AWS installer requires events")
	}
	if o.Paths.DataDir == "" {
		return nil, errors.New("AWS installer requires data directory")
	}
	if o.Context == nil {
		o.Context = context.Background()
	}
	if o.StepTimeout <= 0 {
		o.StepTimeout = 20 * time.Minute
	}
	o.Paths.Env = appendEnvCopy(o.Paths.Env)
	o.Paths.FixedBins = appendEnvCopy(o.Paths.FixedBins)
	o.Paths.FixedBrews = appendEnvCopy(o.Paths.FixedBrews)
	ctx, cancel := context.WithCancel(o.Context)
	return &Installer{options: o, job: InstallJob{Tool: Tool, State: Idle}, ctx: ctx, cancel: cancel, cache: NewVersionCache()}, nil
}
func appendEnvCopy(s []string) []string {
	if s == nil {
		return nil
	}
	return append([]string{}, s...)
}
func cloneJob(j InstallJob) InstallJob {
	if j.StartedAt != nil {
		v := *j.StartedAt
		j.StartedAt = &v
	}
	if j.FinishedAt != nil {
		v := *j.FinishedAt
		j.FinishedAt = &v
	}
	if j.Error != nil {
		v := *j.Error
		j.Error = &v
	}
	return j
}
func (i *Installer) Snapshot() InstallJob { i.mu.Lock(); defer i.mu.Unlock(); return cloneJob(i.job) }
func (i *Installer) appendLog(line string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.job.LogTail += line
	if !strings.HasSuffix(line, "\n") {
		i.job.LogTail += "\n"
	}
	if len(i.job.LogTail) > 4096 {
		cut := len(i.job.LogTail) - 4096
		for cut < len(i.job.LogTail) && !utf8.RuneStart(i.job.LogTail[cut]) {
			cut++
		}
		i.job.LogTail = i.job.LogTail[cut:]
	}
}
func (i *Installer) publish(state InstallState) {
	_, _ = i.options.Events.Publish(events.AwsInstallUpdated{Tool: Tool, State: string(state)})
}
func (i *Installer) Start() InstallJob {
	i.mu.Lock()
	if i.closed || i.job.State == Running {
		j := cloneJob(i.job)
		i.mu.Unlock()
		return j
	}
	now := chronotime.Now()
	i.job = InstallJob{Tool: Tool, State: Running, StartedAt: &now}
	i.wg.Add(1)
	i.mu.Unlock()
	i.publish(Running)
	go func() {
		defer i.wg.Done()
		path, err := i.install()
		state := Done
		var failure *string
		if err != nil {
			state = Failed
			v := err.Error()
			failure = &v
			i.appendLog("error: " + v)
		} else {
			i.appendLog("installed: " + path)
		}
		now := chronotime.Now()
		i.mu.Lock()
		i.job.State = state
		i.job.FinishedAt = &now
		i.job.Error = failure
		i.mu.Unlock()
		i.publish(state)
	}()
	return i.Snapshot()
}
func (i *Installer) Close() error {
	i.mu.Lock()
	i.closed = true
	i.cancel()
	i.mu.Unlock()
	i.wg.Wait()
	return nil
}
func (i *Installer) Status(ctx context.Context) Status {
	p := Locate(i.options.Paths)
	var v *string
	if p != nil {
		v = i.cache.Get(ctx, *p, i.options.Paths.Env)
	}
	return Status{Installed: p != nil, Version: v, Path: p, Install: i.Snapshot()}
}
func (i *Installer) install() (string, error) {
	p := i.options.Paths
	if bin := Locate(p); bin != nil {
		i.appendLog("aws already present at " + *bin)
		return *bin, nil
	}
	brew := LocateInPath("brew", p.Env)
	if brew == nil {
		fixed := p.FixedBrews
		if fixed == nil {
			fixed = []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"}
		}
		brew = firstFile(fixed)
	}
	if brew != nil {
		i.appendLog("$ " + *brew + " install awscli")
		if e := i.step(*brew, []string{"install", "awscli"}); e != nil {
			return "", e
		}
	} else {
		if e := i.installPkg(); e != nil {
			return "", e
		}
	}
	bin := Locate(p)
	if bin == nil {
		return "", errors.New("install finished but no `aws` binary was found on the ladder")
	}
	if v := Version(i.ctx, *bin, p.Env); v != nil {
		i.appendLog("aws-cli/" + *v + " at " + *bin)
		return *bin, nil
	}
	return "", fmt.Errorf("%s does not run (`aws --version` failed)", *bin)
}
func (i *Installer) installPkg() error {
	p := i.options.Paths
	if p.Home == "" {
		return errors.New("no home directory")
	}
	tmp := filepath.Join(p.DataDir, "tmp/aws-install")
	if e := os.MkdirAll(tmp, 0777); e != nil {
		return fmt.Errorf("create %s: %s", tmp, ioError(e))
	}
	pkg := filepath.Join(tmp, "AWSCLIV2.pkg")
	i.appendLog("$ curl -fsSL -o " + pkg + " " + pkgURL)
	if e := i.step("curl", []string{"-fsSL", "-o", pkg, pkgURL}); e != nil {
		return e
	}
	i.appendLog("$ installer -pkg AWSCLIV2.pkg -target CurrentUserHomeDirectory")
	if e := i.step("installer", []string{"-pkg", pkg, "-target", "CurrentUserHomeDirectory"}); e != nil {
		return e
	}
	_ = removeFile(pkg)
	bin := filepath.Join(p.DataDir, "bin")
	if e := os.MkdirAll(bin, 0777); e != nil {
		return fmt.Errorf("create %s: %s", bin, ioError(e))
	}
	for _, name := range []string{"aws", "aws_completer"} {
		target := filepath.Join(p.Home, "aws-cli", name)
		if !isFile(target) {
			return fmt.Errorf("pkg installer did not produce %s", target)
		}
		link := filepath.Join(bin, name)
		_ = removeFile(link)
		if e := os.Symlink(target, link); e != nil {
			return fmt.Errorf("symlink %s: %s", link, ioError(e))
		}
		i.appendLog(link + " -> " + target)
	}
	return nil
}
func (i *Installer) step(program string, args []string) error {
	resolved, resolveErr := ResolveProgram(program, i.options.Paths.Env)
	if resolveErr != nil {
		return fmt.Errorf("run %s: %s", program, ioError(resolveErr))
	}
	ctx, cancel := context.WithTimeout(i.ctx, i.options.StepTimeout)
	defer cancel()
	stdout, stderr, err := runOutput(ctx, resolved, args, withEnv(withEnv(i.options.Paths.Env, "HOMEBREW_NO_AUTO_UPDATE", "1"), "NONINTERACTIVE", "1"))
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%s timed out", program)
	}
	if err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			return fmt.Errorf("run %s: %s", program, ioError(err))
		}
	}
	text := lossy(stdout) + lossy(stderr)
	if strings.TrimSpace(text) != "" {
		i.appendLog(trimEnd(text))
	}
	if err != nil {
		return fmt.Errorf("%s exited with %d", program, err.(*exec.ExitError).ExitCode())
	}
	return nil
}
func ioError(err error) string {
	var no syscall.Errno
	if errors.As(err, &no) {
		s := no.Error()
		if len(s) > 0 {
			s = strings.ToUpper(s[:1]) + s[1:]
		}
		return fmt.Sprintf("%s (os error %d)", s, no)
	}
	return err.Error()
}

// Rust remove_file unlinks files/symlinks and never removes an empty directory.
func removeFile(path string) error { return syscall.Unlink(path) }
