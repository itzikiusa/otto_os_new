package product

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"otto/internal/core"
	"otto/internal/ownedcommand"
	"otto/internal/rustutf8"
	"otto/internal/sourceexec"
	"path/filepath"
	"strings"
	"time"
)

type BlenderOSOptions struct {
	Environment []string
	TempDir     string
}
type BlenderOSExecutor struct {
	options BlenderOSOptions
	owner   *ownedcommand.Executor
}

func NewBlenderOSExecutor(o BlenderOSOptions) (*BlenderOSExecutor, error) {
	if o.Environment == nil || !filepath.IsAbs(o.TempDir) {
		return nil, errors.New("Blender executor requires captured environment and absolute scratch directory")
	}
	owner, err := ownedcommand.NewExecutor(context.Background(), ownedcommand.ExecutorOptions{Environment: o.Environment, TempDir: o.TempDir})
	if err != nil {
		return nil, err
	}
	o.Environment = append([]string{}, o.Environment...)
	return &BlenderOSExecutor{options: o, owner: owner}, nil
}
func blenderLiteralProgram(s string) string {
	if !strings.ContainsRune(s, os.PathSeparator) {
		return "." + string(os.PathSeparator) + s
	}
	return s
}

// blenderWaitOwned is the only reaper. Native observation uses WNOWAIT, so
// group cleanup is fenced before Wait releases the leader's original PID.
type blenderOwnershipError struct{ err error }

func (e blenderOwnershipError) Error() string {
	return "blender child ownership unproved: " + e.err.Error()
}
func (e blenderOwnershipError) Unwrap() error           { return e.err }
func (e blenderOwnershipError) UnprovedChildOwnership() {}
func blenderSharedResult(err error) error {
	var unproved ownedcommand.OwnershipError
	if errors.As(err, &unproved) {
		return blenderOwnershipError{unproved.Err}
	}
	return err
}
func blenderSignalOwned(probe, signal func() error) error {
	return blenderSharedResult(ownedcommand.Signal(probe, signal))
}
func blenderRetireOwned(probe, group, direct func() error) error {
	return blenderSharedResult(ownedcommand.Retire(probe, group, direct))
}
func blenderStopObservedGroup(observe func() (bool, error), quiescent func() (bool, error), retire func() error) error {
	return blenderSharedResult(ownedcommand.StopObservedGroup(observe, quiescent, retire))
}
func blenderWaitOwned(ctx context.Context, observe func() (bool, error), stop, wait func() error) error {
	return blenderSharedResult(ownedcommand.Wait(ctx, observe, stop, wait))
}

func (e *BlenderOSExecutor) Close(ctx context.Context) error {
	return blenderSharedResult(e.owner.Close(ctx))
}
func (e *BlenderOSExecutor) Run(ctx context.Context, c BlenderCommand) (BlenderOutput, error) {
	if err := ctx.Err(); err != nil {
		return BlenderOutput{}, err
	}
	if c.Timeout <= 0 {
		return BlenderOutput{}, errors.New("Blender command deadline is required")
	}
	output, err := e.owner.Run(ctx, ownedcommand.Command{Program: c.Program, Args: c.Args, Dir: c.Dir, Timeout: c.Timeout, IgnoreStderr: c.Version, Consume: func(stdout, stderr *os.File) ([]byte, []byte, error) {
		if c.Version {
			out, e := blenderVersionLine(stdout)
			return out, nil, e
		}
		out, e := blenderFileTail(stdout, 12)
		if e != nil {
			return nil, nil, e
		}
		tail, e := blenderFileTail(stderr, 12)
		return out, tail, e
	}})
	if err != nil {
		var unproved ownedcommand.OwnershipError
		if errors.As(err, &unproved) {
			return BlenderOutput{}, blenderSharedResult(err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return BlenderOutput{}, core.Error{Kind: core.Upstream, Detail: "blender render timed out after 120s"}
		}
		var operation ownedcommand.OperationError
		if errors.As(err, &operation) {
			label := "blender"
			switch operation.Stage {
			case "capture":
				label = "blender capture"
			case "spawn":
				label = "spawn blender"
			}
			return BlenderOutput{}, mediaIOError(label, operation.Err)
		}
		return BlenderOutput{}, err
	}
	out := BlenderOutput{Stdout: output.Stdout, Stderr: output.Stderr, ExitCode: output.ExitCode, Status: output.Status}
	if out.ExitCode >= 0 {
		out.Status = "exit status: " + blenderExitNumber(out.ExitCode)
	}
	return out, nil
}
func blenderExitNumber(v int) string {
	if v == 0 {
		return "0"
	}
	const digits = "0123456789"
	var b [20]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = digits[v%10]
		v /= 10
	}
	return string(b[i:])
}
func blenderVersionLine(f *os.File) ([]byte, error) {
	if _, e := f.Seek(0, 0); e != nil {
		return nil, e
	}
	r := bufio.NewReader(f)
	for {
		line, e := r.ReadString('\n')
		if strings.HasPrefix(strings.TrimLeftFunc(rustutf8.Lossy([]byte(line)), blenderSpace), "Blender ") {
			return []byte(line), nil
		}
		if e == io.EOF {
			return nil, nil
		}
		if e != nil {
			return nil, e
		}
	}
}

// Only the final source twelve lines are materialized; complete streams are
// captured in private files, avoiding an unbounded in-memory stdout/stderr buffer.
func blenderFileTail(f *os.File, n int) ([]byte, error) {
	if _, e := f.Seek(0, 0); e != nil {
		return nil, e
	}
	r := bufio.NewReader(f)
	lines := make([]string, 0, n)
	terminated := false
	for {
		line, e := r.ReadString('\n')
		if len(line) > 0 {
			terminated = strings.HasSuffix(line, "\n")
			if terminated {
				line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			}
			if len(lines) == n {
				copy(lines, lines[1:])
				lines = lines[:n-1]
			}
			lines = append(lines, line)
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
	}
	s := strings.Join(lines, "\n")
	if terminated {
		s += "\n"
	}
	return []byte(s), nil
}

var _ = time.Second

// Keep the Product boundary on the shared captured Unix executable resolver.
func blenderResolveProgram(program, cwd string, env []string) (string, error) {
	return sourceexec.ResolveProgram(program, cwd, env)
}
