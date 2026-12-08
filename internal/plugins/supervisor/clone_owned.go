package supervisor

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"otto/internal/core"
	"otto/internal/ownedcommand"
	"otto/internal/transcript"
)

type pluginCloneExecutor interface {
	Run(context.Context, ownedcommand.Command) (ownedcommand.Output, error)
	Close(context.Context) error
}

// Called under the same lifecycle lock as install/replace and Close. The
// original executor stays attached to Manager after failed ownership proof;
// shutdown cancels it before waiting for this management operation's lock.
func (m *Manager) cloneRepository(ctx context.Context, source, dest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	request, cancel := context.WithCancel(ctx)
	linked := make(chan struct{})
	stop := context.AfterFunc(m.shutdown, func() { defer close(linked); cancel() })
	defer func() {
		cancel()
		if !stop() {
			<-linked
		}
	}()
	if err := request.Err(); err != nil {
		return err
	}
	args := []string{"-c", "protocol.allow=never", "-c", "protocol.http.allow=always", "-c", "protocol.https.allow=always", "clone", "--depth", "1", "--", source, dest}
	// Reuse source PATH/cwd spelling and argv[0] rules before native launch. The
	// real executor receives only the already selected captured environment.
	prepared, err := prepareCommand(Command{Argv: append([]string{"git"}, args...), Env: append([]string{}, m.cloneEnvironment...)})
	if err != nil {
		return core.Error{Kind: core.Internal, Detail: "git clone: " + err.Error()}
	}
	if m.cloneExecutor == nil {
		directory := m.cfg.DataDir
		if !filepath.IsAbs(directory) {
			cwd, e := os.Getwd()
			if e != nil {
				return e
			}
			directory = cwd + string(os.PathSeparator) + directory
		}
		if err = os.MkdirAll(directory, 0700); err != nil {
			return err
		}
		executor, e := ownedcommand.NewExecutor(m.shutdown, ownedcommand.ExecutorOptions{Environment: m.cloneEnvironment, TempDir: directory})
		if e != nil {
			return e
		}
		m.cloneExecutor = executor
	}
	// Rust output().stdout is ignored; only stderr enters its failure detail.
	// Preserve complete source stderr, including lossy UTF8, after original group,
	// exit notifier, sole Wait and capture joins. No mixed stdout/error tail.
	out, err := m.cloneExecutor.Run(request, ownedcommand.Command{Program: prepared.Path, Argv0: "git", Args: args, HardenGit: true, IgnoreStdout: true})
	if err != nil {
		var unproved interface{ UnprovedChildOwnership() }
		if errors.As(err, &unproved) || request.Err() != nil {
			return err
		}
		return core.Error{Kind: core.Internal, Detail: "git clone: " + err.Error()}
	}
	if out.ExitCode != 0 {
		return core.Error{Kind: core.Invalid, Detail: "git clone failed: " + transcript.LossyUTF8(out.Stderr)}
	}
	return nil
}
