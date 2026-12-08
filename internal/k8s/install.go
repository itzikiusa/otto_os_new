package k8s

import (
	"context"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"runtime"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

type Tool string

const (
	KubectlTool Tool = "kubectl"
	K9sTool     Tool = "k9s"
)

type InstallState string

const (
	InstallIdle    InstallState = "idle"
	InstallRunning InstallState = "running"
	InstallDone    InstallState = "done"
	InstallFailed  InstallState = "failed"
)
const InstallLogTailCap = 8 * 1024

type InstallJob struct {
	Tool       Tool             `json:"tool"`
	State      InstallState     `json:"state"`
	LogTail    string           `json:"log_tail"`
	StartedAt  *chronotime.Time `json:"started_at,omitempty"`
	FinishedAt *chronotime.Time `json:"finished_at,omitempty"`
	Error      *string          `json:"error,omitempty"`
}
type ToolStatus struct {
	Installed bool    `json:"installed"`
	Version   *string `json:"version,omitempty"`
	Path      *string `json:"path,omitempty"`
}
type InstallerOptions struct {
	Executor Executor
	Events   *events.Bus
	Locator  ToolLocator
	Arch     string
}
type Installer struct {
	mu        sync.Mutex
	jobs      map[Tool]InstallJob
	options   InstallerOptions
	ctx       context.Context
	cancel    context.CancelFunc
	work      sync.WaitGroup
	closed    bool
	closeOnce sync.Once
}

func NewInstaller(o InstallerOptions) (*Installer, error) {
	if o.Events == nil {
		return nil, errors.New("Kubernetes installer requires the shared event bus")
	}
	if o.Executor == nil {
		o.Executor = OSExecutor{}
	}
	if o.Arch == "" {
		o.Arch = runtime.GOARCH
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Installer{jobs: map[Tool]InstallJob{}, options: o, ctx: ctx, cancel: cancel}, nil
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
func (i *Installer) jobLocked(tool Tool) InstallJob {
	j, ok := i.jobs[tool]
	if !ok {
		j = InstallJob{Tool: tool, State: InstallIdle}
	}
	return j
}
func (i *Installer) Job(tool Tool) InstallJob {
	i.mu.Lock()
	defer i.mu.Unlock()
	return cloneJob(i.jobLocked(tool))
}
func (i *Installer) appendLog(tool Tool, line string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	j := i.jobLocked(tool)
	if j.LogTail != "" && !strings.HasSuffix(j.LogTail, "\n") {
		j.LogTail += "\n"
	}
	j.LogTail += strings.TrimRightFunc(line, unicode.IsSpace)
	if len(j.LogTail) > InstallLogTailCap {
		cut := len(j.LogTail) - InstallLogTailCap
		if n := strings.IndexByte(j.LogTail[cut:], '\n'); n >= 0 {
			cut += n + 1
		}
		for cut < len(j.LogTail) && !utf8.RuneStart(j.LogTail[cut]) {
			cut++
		}
		j.LogTail = j.LogTail[cut:]
	}
	i.jobs[tool] = j
}
func (i *Installer) broadcast(tool Tool, state InstallState) {
	_, _ = i.options.Events.Publish(events.K8sInstallUpdated{Tool: string(tool), State: string(state)})
}
func (i *Installer) startJob(tool Tool, work func(context.Context) (string, error)) (InstallJob, error) {
	if tool != KubectlTool && tool != K9sTool {
		return InstallJob{}, core.Error{Kind: core.Invalid, Detail: "unknown Kubernetes tool"}
	}
	i.mu.Lock()
	if i.closed {
		i.mu.Unlock()
		return InstallJob{}, core.Error{Kind: core.Internal, Detail: "Kubernetes installer closed"}
	}
	if j := i.jobLocked(tool); j.State == InstallRunning {
		i.mu.Unlock()
		return cloneJob(j), nil
	}
	now := chronotime.Now()
	snapshot := InstallJob{Tool: tool, State: InstallRunning, StartedAt: &now}
	i.jobs[tool] = snapshot
	i.work.Add(1)
	i.mu.Unlock()
	i.broadcast(tool, InstallRunning)
	go func() {
		defer i.work.Done()
		path, e := work(i.ctx)
		state := InstallDone
		if e == nil {
			i.appendLog(tool, "installed at "+path)
		} else {
			state = InstallFailed
			i.appendLog(tool, "failed: "+e.Error())
		}
		i.mu.Lock()
		j := i.jobLocked(tool)
		j.State = state
		now := chronotime.Now()
		j.FinishedAt = &now
		if e != nil {
			message := e.Error()
			j.Error = &message
		}
		i.jobs[tool] = j
		i.mu.Unlock()
		i.broadcast(tool, state)
	}()
	return cloneJob(snapshot), nil
}
func (i *Installer) Start(tool Tool, dataDir string) (InstallJob, error) {
	return i.startJob(tool, func(ctx context.Context) (string, error) { return i.install(ctx, tool, dataDir) })
}
func (i *Installer) Close() {
	i.closeOnce.Do(func() { i.mu.Lock(); i.closed = true; i.cancel(); i.mu.Unlock(); i.work.Wait() })
}
func DownloadArch(arch string) string {
	if arch == "aarch64" || arch == "arm64" {
		return "arm64"
	}
	return "amd64"
}
