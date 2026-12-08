package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/ownedcommand"
	"otto/internal/spa"
)

const (
	localDelveProbeBudget    = 400 * time.Millisecond
	localDelveStartupBudget  = 17 * time.Second
	localDelveDiagnosticSize = 256 << 10
)

var errLocalDelveAlreadyStarted = errors.New("local Delve transport start already attempted")

// localDelvePlan contains fields from host adapter resolution, after local
// target and project/path authorization. It is not a request body.
type localDelvePlan struct {
	targetKind, adapterName, executable, cwd string
	adapterArgs, environment                 []string
	goBuild                                  *localDelveGoBuild
}

type localDelveLaunch struct {
	goBuildDirectory string
	used             atomic.Bool
	start            func(context.Context) (localDelvePipes, error)
	close            func(context.Context) error
}

type localDelvePipes struct {
	fromWorker  io.Reader
	toWorker    io.Writer
	diagnostics io.ReadCloser
}

type localDelveTransport struct {
	FromWorker  io.Reader
	ToWorker    io.Writer
	Diagnostics *bufio.Reader
	AdapterPID  int
}

func prepareLocalDelveWorker(request, lifetime context.Context, actor auth.Context, packages *spa.FirstPartyPluginUI, tempDir string, plan localDelvePlan) (*localDelveLaunch, error) {
	credential := auth.RequestCredentialFrom(request)
	if actor.ManagedSessionID != nil || actor.MCPSessionID != nil || actor.MCPOnly || actor.Scope != nil {
		credential.RootWithheld = true
	}
	request = auth.WithRequestCredential(request, credential)
	if !auth.RootAuthority(request, actor.EffectiveUser) {
		return nil, auth.RootRefusal(request)
	}
	if plan.targetKind != "local" || plan.adapterName != "dlv" ||
		!filepath.IsAbs(plan.executable) || filepath.Base(plan.executable) != "dlv" ||
		len(plan.adapterArgs) != 2 || plan.adapterArgs[0] != "dap" || plan.adapterArgs[1] != "--listen=127.0.0.1:0" ||
		!filepath.IsAbs(plan.cwd) || !filepath.IsAbs(tempDir) || plan.environment == nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "unsupported local Delve transport plan"}
	}
	if err := request.Err(); err != nil {
		return nil, err
	}
	if err := lifetime.Err(); err != nil {
		return nil, err
	}
	selected, ok := packages.ResolveActive("ide")
	if !ok || selected.Worker.Path == "" {
		return nil, errors.New("no verified IDE Delve worker selected")
	}
	if plan.goBuild != nil {
		var err error
		tempDir, err = filepath.EvalSymlinks(tempDir)
		if err != nil {
			return nil, err
		}
	}
	private, err := os.MkdirTemp(tempDir, "otto-dlv-")
	if err != nil {
		return nil, err
	}
	worker := filepath.Join(private, filepath.Base(selected.Worker.Path))
	if err = copyVerifiedSavedPlanner(selected.Worker, worker); err != nil {
		_ = os.RemoveAll(private)
		return nil, err
	}
	probeOwner, err := ownedcommand.NewExecutor(lifetime, ownedcommand.ExecutorOptions{Environment: []string{}, TempDir: private})
	if err != nil {
		_ = os.RemoveAll(private)
		return nil, err
	}
	streamOwner, err := ownedcommand.NewExecutor(lifetime, ownedcommand.ExecutorOptions{Environment: plan.environment, TempDir: private})
	if err != nil {
		_ = probeOwner.Close(context.Background()) // No command has started.
		_ = os.RemoveAll(private)
		return nil, err
	}
	var compiler *ownedcommand.Executor
	var buildDirectory string
	if plan.goBuild != nil {
		compiler, err = ownedcommand.NewExecutor(lifetime, ownedcommand.ExecutorOptions{
			Environment: plan.goBuild.environment(private), TempDir: private,
		})
		if err != nil {
			// No command has started. These owners have no retained leases.
			_ = streamOwner.Close(context.Background())
			_ = probeOwner.Close(context.Background())
			_ = os.RemoveAll(private)
			return nil, err
		}
		buildDirectory = private
	}
	return &localDelveLaunch{
		goBuildDirectory: buildDirectory,
		start: func(ctx context.Context) (localDelvePipes, error) {
			probeCtx, cancel := context.WithTimeout(ctx, localDelveProbeBudget)
			defer cancel()
			probe, err := probeOwner.Run(probeCtx, ownedcommand.Command{
				Program: worker, Args: []string{"--local-debug-dap-profile", "dlv"}, Dir: private,
				Consume: func(stdout, _ *os.File) ([]byte, []byte, error) {
					if _, err := stdout.Seek(0, io.SeekStart); err != nil {
						return nil, nil, err
					}
					reply, err := io.ReadAll(io.LimitReader(stdout, 3))
					return reply, nil, err
				},
			})
			if err != nil {
				return localDelvePipes{}, err
			}
			if probe.ExitCode != 0 || !bytes.Equal(probe.Stdout, []byte("1\n")) {
				return localDelvePipes{}, errors.New("selected IDE worker does not support local Delve protocol v1")
			}
			if compiler != nil {
				if err := plan.goBuild.compile(ctx, compiler, private); err != nil {
					return localDelvePipes{}, err
				}
			}
			current, ok := packages.ResolveActive("ide")
			if !ok || current != selected {
				return localDelvePipes{}, errors.New("IDE worker selection changed before Delve launch")
			}
			stream, err := streamOwner.StartStream(ctx, ownedcommand.Command{
				Program: worker, Args: []string{"--local-debug-dap", "dlv", plan.executable}, Dir: plan.cwd,
			})
			if err != nil {
				return localDelvePipes{}, err
			}
			return localDelvePipes{fromWorker: stream.Stdout, toWorker: stream.Stdin, diagnostics: stream.Stderr}, nil
		},
		close: func(ctx context.Context) error {
			failure := errors.Join(streamOwner.Close(ctx), probeOwner.Close(ctx))
			if compiler != nil {
				failure = errors.Join(failure, compiler.Close(ctx))
			}
			if failure != nil {
				return failure // Retain ownership and private bytes for a later Close.
			}
			return os.RemoveAll(private)
		},
	}, nil
}

// Start takes the session lifetime. Close the prepared launch on every
// terminal path, including a refused or canceled startup.
func (l *localDelveLaunch) Start(lifetime context.Context) (*localDelveTransport, error) {
	if !l.used.CompareAndSwap(false, true) {
		return nil, errLocalDelveAlreadyStarted
	}
	pipes, err := l.start(lifetime)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(lifetime, localDelveStartupBudget)
	defer cancel()
	diagnostics := bufio.NewReaderSize(pipes.diagnostics, localDelveDiagnosticSize)
	reply := make(chan error, 1)
	var status struct {
		Ready *bool  `json:"ready"`
		Error string `json:"error"`
		PID   int    `json:"pid"`
	}
	go func() {
		line, err := diagnostics.ReadSlice('\n')
		if err == nil {
			err = json.Unmarshal(line, &status)
		}
		reply <- err
	}()
	select {
	case <-ctx.Done():
		_ = pipes.diagnostics.Close()
		<-reply
		return nil, localDelveStartupError(lifetime)
	case err = <-reply:
		if ctx.Err() != nil {
			return nil, localDelveStartupError(lifetime)
		}
		if err != nil || status.Ready == nil {
			return nil, errors.New("Go Delve transport ended before readiness")
		}
	}
	if !*status.Ready {
		if status.Error == "" {
			return nil, errors.New("Go Delve transport failed to start")
		}
		return nil, errors.New(status.Error)
	}
	if status.PID < 1 || status.Error != "" {
		return nil, errors.New("invalid Go Delve readiness status")
	}
	return &localDelveTransport{FromWorker: pipes.fromWorker, ToWorker: pipes.toWorker, Diagnostics: diagnostics, AdapterPID: status.PID}, nil
}

func localDelveStartupError(lifetime context.Context) error {
	if err := lifetime.Err(); err != nil {
		return err
	}
	return errors.New("Go Delve transport did not finish startup")
}

// Close cancels and reaps the same original worker launch and its process
// group. The session owner must also join its own DAP and diagnostic readers.
func (l *localDelveLaunch) Close(ctx context.Context) error { return l.close(ctx) }
