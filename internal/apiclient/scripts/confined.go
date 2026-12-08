package scripts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"
)

const darwinLauncher = "/usr/bin/sandbox-exec"

// ConfinedOptions is trusted deployment configuration. Jobs cannot select a
// launcher, arguments, policy, grants or scratch directory. Executable must be
// the owned canonical deployment artifact, outside every private job directory.
type ConfinedOptions struct {
	Executable         string
	TemporaryDirectory string
}

// ConfinedRunner is the production-facing type. Its private Runner retains the
// same admission, cancellation, process group, exit observer and sole Wait owner.
// New is available only for explicitly synthetic, unconfined process fixtures.
type ConfinedRunner struct{ runner *Runner }

func NewConfined(options ConfinedOptions) (*ConfinedRunner, error) {
	return newConfined(options, runtime.GOOS, darwinLauncher)
}

// Test-only host simulations can inspect commands without running a launcher.
// Production has no exported launcher/platform injection or unconfined fallback.
func newConfined(options ConfinedOptions, platform, launcher string) (*ConfinedRunner, error) {
	if platform != "darwin" {
		return nil, errors.New("confined scripts require Darwin sandbox-exec")
	}
	helper, err := inspectArtifact(options.Executable)
	if err != nil {
		return nil, fmt.Errorf("script helper configuration: %w", err)
	}
	sandbox, err := inspectArtifact(launcher)
	if err != nil {
		return nil, fmt.Errorf("script confinement launcher configuration: %w", err)
	}
	temporary := options.TemporaryDirectory
	if temporary == "" {
		temporary = os.TempDir()
	}
	if err := absolutePath(temporary); err != nil {
		return nil, fmt.Errorf("script temporary directory configuration: %w", err)
	}
	temporary, err = filepath.EvalSymlinks(temporary)
	if err != nil {
		return nil, fmt.Errorf("script temporary directory configuration: %w", err)
	}
	info, err := os.Stat(temporary)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("script temporary directory must be a directory")
	}
	runner, err := New(Options{Executable: options.Executable, TemporaryDirectory: temporary})
	if err != nil {
		return nil, err
	}
	runner.confined = &confinedLaunch{helper: helper, launcher: sandbox}
	return &ConfinedRunner{runner: runner}, nil
}

func (runner *ConfinedRunner) Run(ctx context.Context, job Job) (Outcome, error) {
	return runner.runner.Run(ctx, job)
}
func (runner *ConfinedRunner) RunPre(ctx context.Context, code string, request Request, vars map[string]string) (Outcome, error) {
	return runner.runner.RunPre(ctx, code, request, vars)
}
func (runner *ConfinedRunner) RunPost(ctx context.Context, code string, response Response, vars map[string]string) (Outcome, error) {
	return runner.runner.RunPost(ctx, code, response, vars)
}
func (runner *ConfinedRunner) Close() error { return runner.runner.Close() }

type ownedArtifact struct {
	path string
	info os.FileInfo
}
type confinedLaunch struct{ helper, launcher ownedArtifact }

func absolutePath(path string) error {
	if !utf8.ValidString(path) || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("path must be canonical absolute UTF-8")
	}
	for _, r := range path {
		if unicode.IsControl(r) {
			return errors.New("control character in confinement path")
		}
	}
	return nil
}
func inspectArtifact(path string) (ownedArtifact, error) {
	if err := absolutePath(path); err != nil {
		return ownedArtifact{}, err
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ownedArtifact{}, err
	}
	if canonical != path {
		return ownedArtifact{}, errors.New("confinement artifact path must not traverse symlinks")
	}
	info, err := os.Stat(path)
	if err != nil {
		return ownedArtifact{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode().Perm()&0022 != 0 {
		return ownedArtifact{}, errors.New("confinement artifact must be regular, executable and not group/world writable")
	}
	return ownedArtifact{path: path, info: info}, nil
}
func (artifact ownedArtifact) unchanged() error {
	current, err := inspectArtifact(artifact.path)
	if err != nil {
		return err
	}
	if !os.SameFile(artifact.info, current.info) || artifact.info.Size() != current.info.Size() || !artifact.info.ModTime().Equal(current.info.ModTime()) || artifact.info.Mode() != current.info.Mode() {
		return errors.New("owned confinement artifact changed since construction")
	}
	return nil
}
func quoteSBPL(path string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(path, `\`, `\\`), `"`, `\"`) + `"`
}
func within(path, parent string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (launch *confinedLaunch) validateArtifacts() error {
	for _, artifact := range []ownedArtifact{launch.helper, launch.launcher} {
		if err := artifact.unchanged(); err != nil {
			return err
		}
	}
	return nil
}

func (launch *confinedLaunch) command(private string) (*exec.Cmd, error) {
	if err := absolutePath(private); err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(private)
	if err != nil {
		return nil, err
	}
	if canonical != private {
		return nil, errors.New("private script directory must not traverse symlinks")
	}
	info, err := os.Stat(private)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, errors.New("private script directory must have mode 0700")
	}
	for _, artifact := range []ownedArtifact{launch.helper, launch.launcher} {
		if within(artifact.path, private) {
			return nil, errors.New("confinement artifact must be outside private script directory")
		}
		if err := artifact.unchanged(); err != nil {
			return nil, err
		}
	}
	return exec.Command(launch.launcher.path, "-p", darwinPolicy(launch.helper.path, private), launch.helper.path, "apiclient-script"), nil
}

// The policy has no system.sb/application import, process-fork, Mach lookup,
// network or executable-scratch grant. Global metadata/root-anchor access is
// explicit dyld bootstrap scope; it does not grant descendant file contents.
const confinedLibraries = `(subpath "/System/Library") (subpath "/usr/lib") (subpath "/System/Volumes/Preboot/Cryptexes/OS/System/Library") (subpath "/System/Volumes/Preboot/Cryptexes/OS/usr/lib") (subpath "/Library/Apple/System/Library")`

func darwinPolicy(helper, private string) string {
	executable := quoteSBPL(helper)
	scratch := quoteSBPL(private)
	return "(version 1)\n(deny default)\n(allow process-exec (literal " + executable + "))\n" +
		"(allow signal (target self))\n(allow sysctl-read)\n(allow file-read-metadata)\n(allow file-read* file-test-existence (literal \"/\"))\n" +
		"(allow file-read* " + confinedLibraries + " (literal " + executable + ") (subpath " + scratch + ") (literal \"/dev/null\") (literal \"/dev/urandom\") (literal \"/dev/random\"))\n" +
		"(allow file-map-executable " + confinedLibraries + " (literal " + executable + "))\n" +
		"(allow file-write* (subpath " + scratch + "))\n(allow file-write-data (literal \"/dev/null\"))\n(deny file-map-executable (subpath " + scratch + "))\n(deny network*)\n"
}

// Both constructors use this builder, then Run alone starts/observes/signals/
// Waits. A confined build error returns no command; no direct-helper retry exists.
func (runner *Runner) commandFor(private string) (*exec.Cmd, error) {
	var command *exec.Cmd
	if runner.confined != nil {
		var err error
		command, err = runner.confined.command(private)
		if err != nil {
			return nil, err
		}
	} else {
		command = exec.Command(runner.executable, runner.arguments...)
	}
	command.Env = []string{}
	command.Dir = private
	return command, nil
}
