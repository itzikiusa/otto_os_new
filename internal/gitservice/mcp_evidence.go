package gitservice

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"

	"otto/internal/core"
	"otto/internal/gitcmd"
	"otto/internal/rustutf8"
	"otto/internal/sourceexec"
)

// ReadMCPCapability retains the source proof-pack's first 8000 characters,
// draining the remaining output and checking the real exit. It has no extra
// command deadline: request cancellation and LocalGit.Close own and join it.
// Only the three source evidence argv shapes can enter this read boundary.
func (g *LocalGit) ReadMCPCapability(request context.Context, args []string) (string, error) {
	if !mcpEvidenceArguments(args) {
		return "", invalid("unsupported MCP evidence read arguments")
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return "", core.Error{Kind: core.Upstream, Detail: "git service is shutting down"}
	}
	g.commands.Add(1)
	g.mu.Unlock()
	defer g.commands.Done()
	ctx, cancel := context.WithCancel(request)
	defer cancel()
	lifecycleDone := make(chan struct{})
	stop := context.AfterFunc(g.lifecycle, func() { defer close(lifecycleDone); cancel() })
	var lifecycleFence sync.Once
	finishLifecycle := func() {
		lifecycleFence.Do(func() {
			if !stop() {
				<-lifecycleDone
			}
		})
	}
	defer finishLifecycle()
	cmd, err := g.mcpEvidenceCommand(ctx, args)
	if err != nil {
		return "", err
	}
	out := &mcpEvidencePrefix{}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	control := newGitStopControl(ctx)
	defer control.cancel()
	if e := runGitOwned(cmd, control, func() bool { return true }, finishLifecycle); e != nil {
		return "", e
	}
	if e := ctx.Err(); e != nil {
		return "", e
	}
	text := []rune(rustutf8.Lossy(out.bytes))
	if len(text) > 8000 {
		text = text[:8000]
	}
	return string(text), nil
}

func (g *LocalGit) mcpEvidenceCommand(ctx context.Context, args []string) (*exec.Cmd, error) {
	argv := append([]string{"-C", g.path}, args...)
	cmd := gitcmd.HardenedStdCommand(argv...)
	environment := g.options.Environment
	if environment == nil {
		environment = os.Environ()
	}
	selected, err := sourceexec.ResolveProgram(g.options.GitBinary, cmd.Dir, environment)
	if err != nil {
		return nil, err
	}
	cmd.Path = selected
	// This selected executable replaces the builder's ambient default lookup.
	cmd.Err = nil
	cmd.Args[0] = g.options.GitBinary
	cmd.Env = append([]string{}, environment...)
	gitcmd.Harden(cmd)
	return cmd, nil
}

type mcpEvidencePrefix struct{ bytes []byte }

func (w *mcpEvidencePrefix) Write(p []byte) (int, error) {
	n := len(p)
	remaining := 32004 - len(w.bytes)
	if remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		w.bytes = append(w.bytes, p...)
	}
	return n, nil
}
func mcpEvidenceArguments(args []string) bool {
	if len(args) == 2 && args[0] == "status" && args[1] == "--porcelain" {
		return true
	}
	if len(args) == 3 && args[0] == "diff" && args[1] == "--stat" && args[2] == "HEAD" {
		return true
	}
	if len(args) != 6 || args[0] != "log" || args[1] != "-n" || args[2] != "20" || args[3] != "--pretty=format:%h %an %ad %s" || args[4] != "--date=short" {
		return false
	}
	ref := args[5]
	if ref == "" || strings.HasPrefix(ref, "-") || strings.Contains(ref, "..") {
		return false
	}
	for _, c := range ref {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_/.", c)) {
			return false
		}
	}
	return true
}
