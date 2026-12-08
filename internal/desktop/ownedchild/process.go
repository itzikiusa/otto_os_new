package ownedchild

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
)

func CaptureArtifact(ctx context.Context, path string) (Artifact, error) {
	if ctx == nil || !absolute(path) {
		return Artifact{}, errors.New("absolute finished artifact required")
	}
	if e := ctx.Err(); e != nil {
		return Artifact{}, e
	}
	f, e := os.Open(path)
	if e != nil {
		return Artifact{}, e
	}
	defer f.Close()
	before, e := f.Stat()
	if e != nil {
		return Artifact{}, e
	}
	if !before.Mode().IsRegular() || before.Mode().Perm()&0111 == 0 {
		return Artifact{}, errors.New("finished executable required")
	}
	h := sha256.New()
	if _, e = io.Copy(h, &cancelReader{ctx, f}); e != nil {
		return Artifact{}, e
	}
	after, e := f.Stat()
	if e != nil {
		return Artifact{}, e
	}
	current, e := os.Stat(path)
	if e != nil {
		return Artifact{}, e
	}
	if !os.SameFile(before, after) || !os.SameFile(after, current) || before.Size() != after.Size() || before.ModTime() != after.ModTime() || after.Size() != current.Size() || after.ModTime() != current.ModTime() {
		return Artifact{}, errors.New("selected executable changed during capture")
	}
	return Artifact{path, hex.EncodeToString(h.Sum(nil))}, nil
}

type cancelReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *cancelReader) Read(b []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.r.Read(b)
}

type Launcher struct {
	request        Start
	environment    []string
	stdout, stderr io.Writer
	mu             sync.Mutex
	started        bool
	process        *Process
	listenerFile   *os.File // borrowed transfer copy; sole Start closes after exec handoff
}

func NewLauncher(v Start, environment []string, stdout, stderr io.Writer) (*Launcher, error) {
	if e := v.Validate(); e != nil {
		return nil, e
	}
	if v.Adoption != nil {
		claim := *v.Adoption
		v.Adoption = &claim
	}
	return &Launcher{request: v, environment: append([]string(nil), environment...), stdout: stdout, stderr: stderr}, nil
}

// NewLauncherWithListener accepts an original reserved transfer file; it never
// discovers, duplicates, closes/rebinds or substitutes the parent listener. The
// caller retains pre-Start cleanup responsibility; sole Start closes this copy
// after exec succeeds or fails. The original reserved Lease stays with caller.
func NewLauncherWithListener(v Start, environment []string, stdout, stderr io.Writer, listenerFile *os.File) (*Launcher, error) {
	if listenerFile == nil || v.Port == 0 {
		return nil, errors.New("owned child requires original listener transfer and concrete port")
	}
	launcher, err := NewLauncher(v, environment, stdout, stderr)
	if err != nil {
		return nil, err
	}
	launcher.listenerFile = listenerFile
	return launcher, nil
}

// Process owns the original exec.Cmd and two inherited private pipes. It never
// signals numeric PIDs or groups. Parent EOF cancels the actual child Server.
type Process struct {
	cmd     *exec.Cmd
	control *pipeControl
}
type pipeControl struct {
	r, w *os.File
	once sync.Once
	err  error
}

func (c *pipeControl) Read(b []byte) (int, error)  { return c.r.Read(b) }
func (c *pipeControl) Write(b []byte) (int, error) { return c.w.Write(b) }
func (c *pipeControl) Close() error {
	c.once.Do(func() { c.err = errors.Join(c.w.Close(), c.r.Close()) })
	return c.err
}
func (p *Process) Control() io.ReadWriteCloser { return p.control }
func (p *Process) Wait() error                 { return p.cmd.Wait() }
func (p *Process) ProcessID() int              { return p.cmd.Process.Pid }
func (l *Launcher) ProcessID() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.process == nil {
		return 0
	}
	return l.process.ProcessID()
}
func (l *Launcher) Start(ctx context.Context) (Child, error) {
	if ctx == nil {
		return nil, errors.New("owned child requires context")
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.started {
		return nil, errors.New("owned child already acquired")
	}
	l.started = true
	if l.listenerFile != nil {
		defer l.listenerFile.Close()
	}
	actual, e := CaptureArtifact(ctx, l.request.Daemon.Path)
	if e != nil {
		return nil, e
	}
	if actual != l.request.Daemon {
		return nil, errors.New("finished daemon selection changed before startup")
	}
	configR, configW, e := os.Pipe()
	if e != nil {
		return nil, e
	}
	readyR, readyW, e := os.Pipe()
	if e != nil {
		_ = configR.Close()
		_ = configW.Close()
		return nil, e
	}
	cmd := exec.Command(l.request.Daemon.Path, Command)
	cmd.Env = append([]string(nil), l.environment...)
	cmd.Stdout = l.stdout
	cmd.Stderr = l.stderr
	cmd.ExtraFiles = []*os.File{configR, readyW}
	if l.listenerFile != nil {
		cmd.ExtraFiles = append(cmd.ExtraFiles, l.listenerFile)
	}
	if e = ctx.Err(); e == nil {
		e = cmd.Start()
	}
	_ = configR.Close()
	_ = readyW.Close()
	if e != nil {
		_ = configW.Close()
		_ = readyR.Close()
		return nil, e
	}
	process := &Process{cmd: cmd, control: &pipeControl{r: readyR, w: configW}}
	l.process = process
	// Never lose an acquired child in the cancellation→handle handoff. The caller
	// receives its partial owner and closes control/joins Wait even on this error.
	return process, ctx.Err()
}
