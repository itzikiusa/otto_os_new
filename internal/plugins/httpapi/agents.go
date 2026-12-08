package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"otto/internal/core"
	"otto/internal/plugins/protocol"
	"otto/internal/transcript"
)

// ClaudeRunner is the actual PTY/transcript/recovery engine, not print mode.
// The third argument is a progress-stall window, reset when the turn advances.
// Implementations preserve source's one-hour attempt cap and three attempts.
type ClaudeRunner interface {
	RunPrompt(context.Context, protocol.AgentRunRequest, time.Duration) (string, error)
}
type ClaudeRunnerFunc func(context.Context, protocol.AgentRunRequest, time.Duration) (string, error)

func (f ClaudeRunnerFunc) RunPrompt(ctx context.Context, req protocol.AgentRunRequest, noProgress time.Duration) (string, error) {
	return f(ctx, req, noProgress)
}

// HeadlessAgents preserves source plugins.rs's Codex subprocess implementation
// and delegates Claude to its separate real PTY engine. Binary/Env/TempDir are
// explicit test/host injection seams; zero values use CODEX_BIN and OS defaults.
type HeadlessAgents struct {
	Claude      ClaudeRunner
	CodexBinary string
	Env         []string
	TempDir     string
	Codex       *CodexRuntime
}

func (r HeadlessAgents) Run(ctx context.Context, req protocol.AgentRunRequest) (string, error) {
	provider := "claude"
	if req.Provider != nil && strings.TrimSpace(*req.Provider) != "" {
		provider = strings.TrimSpace(*req.Provider)
	}
	if req.Cwd == nil {
		cwd := "."
		req.Cwd = &cwd
	}
	switch provider {
	case "claude":
		if r.Claude == nil {
			return "", errors.New("plugin host Claude PTY runtime is unavailable")
		}
		return r.Claude.RunPrompt(ctx, req, protocol.ClaudeNoProgressWindow)
	case "codex":
		return r.runCodex(ctx, req)
	default:
		return "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("provider %q has no headless runner (supported: claude, codex)", provider)}
	}
}
func (r HeadlessAgents) runCodex(ctx context.Context, req protocol.AgentRunRequest) (string, error) {
	if r.Codex == nil {
		return "", upstream("plugin host Codex owned runtime is unavailable")
	}
	return r.Codex.run(ctx, req)
}

// Source reports lossy UTF8, capped by Unicode characters rather than bytes.
func codexFailureDetail(status string, stderr []byte) string {
	runes := []rune(transcript.LossyUTF8(stderr))
	if len(runes) > 300 {
		runes = runes[:300]
	}
	return "codex exec failed (" + status + "): " + string(runes)
}

func upstream(message string) error { return core.Error{Kind: core.Upstream, Detail: message} }

// stderr only contributes its first 300 characters to an error. Retain a
// bounded prefix rather than buffering an unbounded subprocess diagnostic log.
type prefixBuffer struct {
	data  []byte
	limit int
}

func (b *prefixBuffer) Write(p []byte) (int, error) {
	n := len(p)
	room := b.limit - len(b.data)
	if room > len(p) {
		room = len(p)
	}
	if room > 0 {
		b.data = append(b.data, p[:room]...)
	}
	return n, nil
}
