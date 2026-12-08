package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"otto/internal/dbviewer"
	"otto/internal/e2eprotocol"
	"otto/internal/orchestrator"
	"otto/internal/transcript"
)

// One lifetime-owned real PTY runner backs all one-shot orchestrator consumers.
// Construction does not resolve/execute a CLI or inspect transcript files.
type orchestratorRuntime struct {
	runner       *orchestrator.Runner
	orchestrator *orchestrator.Orchestrator
	drafter      *dbviewer.AgentSQLDrafter
}

func orchestratorLookup(options BootOptions) func(string) (string, bool) {
	if options.ProviderHost.LookupEnv != nil {
		return options.ProviderHost.LookupEnv
	}
	return os.LookupEnv
}

// Preserve the nonempty source value itself: boot/build.rs trims only to decide
// whether CLAUDE_BIN is blank, not to rewrite an operator-supplied executable.
func orchestratorBinary(options BootOptions) string {
	value, ok := orchestratorLookup(options)("CLAUDE_BIN")
	if ok && strings.TrimSpace(value) != "" {
		return value
	}
	return "claude"
}

func orchestratorRoots(options BootOptions, home string) transcript.TranscriptRoots {
	lookup := orchestratorLookup(options)
	explicit, _ := lookup(transcript.RootsEnvironment)
	e2e, _ := lookup("OTTO_E2E")
	e2e = strings.TrimSpace(e2e)
	env := transcript.RootsEnv{Explicit: explicit, Isolated: e2e == "1" || strings.EqualFold(e2e, "true")}
	if codex, ok := lookup("CODEX_HOME"); ok && codex != "" {
		env.CodexHome = &codex
	}
	// The source fresh Claude runner calls for_session(Null,home,None,None).
	// Passing the daemon dataDir here would change isolated/profile semantics.
	return env.ForSession(nil, home, nil, nil)
}

func composeOrchestrator(parent context.Context, options BootOptions) (*orchestratorRuntime, error) {
	if parent == nil {
		return nil, errors.New("orchestrator requires daemon lifetime")
	}
	if options.Home == nil {
		return nil, errors.New("orchestrator requires explicit owned HOME")
	}
	home, ok := options.Home()
	if !ok || !filepath.IsAbs(home) {
		return nil, errors.New("orchestrator requires explicit absolute owned HOME")
	}
	env := [][2]string{{"HOME", home}}
	if path, ok := orchestratorLookup(options)("PATH"); ok {
		env = append(env, [2]string{"PATH", path})
	}
	offline, _ := orchestratorLookup(options)("OTTO_E2E")
	runner, err := orchestrator.NewRunner(orchestrator.RunnerOptions{OfflineE2E: e2eprotocol.Enabled(offline), Binary: orchestratorBinary(options), Home: home, Roots: orchestratorRoots(options, home), Env: env, Lifecycle: parent})
	if err != nil {
		return nil, err
	}
	service := orchestrator.NewOrchestrator(runner)
	// Source DbViewerCtx::drafter uses the neutral process temp directory rather
	// than any user's workspace; schema and question are the drafting context.
	drafter, err := dbviewer.NewAgentSQLDrafter(service, os.TempDir())
	if err != nil {
		runner.Close()
		return nil, err
	}
	return &orchestratorRuntime{runner: runner, orchestrator: service, drafter: drafter}, nil
}

// Runner.Close cancels accepted turns, joins PTY/process teardown and rejects
// later admission. Shared DB/manager/store ownership stays with the host.
func (r *orchestratorRuntime) Close() {
	if r != nil {
		r.runner.Close()
	}
}
