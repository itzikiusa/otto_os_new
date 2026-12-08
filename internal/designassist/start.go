package designassist

import (
	"context"
	"encoding/json"
	"log/slog"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"path/filepath"
	"strings"
	"time"
)

const ReadyWait = 20 * time.Second

type AssistRequest struct {
	Prompt     string          `json:"prompt"`
	Mode       *string         `json:"mode,omitempty"`
	Selection  json.RawMessage `json:"selection,omitempty"`
	References []string        `json:"references,omitempty"`
	Provider   *string         `json:"provider,omitempty"`
	Model      *string         `json:"model,omitempty"`
}

func cleanPrompt(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", invalid("prompt must not be empty")
	}
	return takeChars(p, MaxPromptChars), nil
}
func cleanSelection(raw json.RawMessage) (json.RawMessage, error) {
	if raw == nil {
		return nil, nil
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return nil, invalid(e.Error())
	}
	if v == nil {
		return nil, nil
	}
	return designhall.BoundJSON(raw, MaxSelectionBytes, "selection")
}

// Start performs the source preflight synchronously, then owns a concrete
// AssistJob independently of caller disconnect. Its return is a live/final
// snapshot, never a canned successful agent result.
func (r *Runtime) Start(ctx context.Context, user identity.User, id string, req AssistRequest) (Turn, error) {
	ctx, done, e := r.admit(ctx)
	if e != nil {
		return Turn{}, e
	}
	defer done()
	prompt, e := cleanPrompt(req.Prompt)
	if e != nil {
		return Turn{}, e
	}
	mode, e := ParseMode(req.Mode)
	if e != nil {
		return Turn{}, e
	}
	selection, e := cleanSelection(req.Selection)
	if e != nil {
		return Turn{}, e
	}
	a, e := r.loadEditable(ctx, user, id, auth.Editor)
	if e != nil {
		return Turn{}, e
	}
	head, base, e := r.o.Design.HeadContent(ctx, a)
	if e != nil {
		return Turn{}, e
	}
	adapter, e := AdapterFor(a.Format, base)
	if e != nil {
		return Turn{}, e
	}
	work := r.o.Design.WorkFile(a)
	if work == nil {
		return Turn{}, invalid(a.Format + " artifacts have no editable working copy")
	}
	dir := filepath.Dir(*work)
	turnID := core.NewID()
	guard, e := r.registry.tryBusy(a.ID, "turn:"+turnID)
	if e != nil {
		return Turn{}, e
	}
	transferred := false
	defer func() {
		if !transferred {
			guard.Close()
		}
	}()
	ws, e := r.o.Workspaces.Get(ctx, a.WorkspaceID)
	if e != nil {
		return Turn{}, e
	}
	provider := r.o.Resolver.ResolveOrFallback(ctx, &ws, req.Provider, "design_assist")
	existing := StoredSession(a.Meta, provider)
	assembled, e := r.assemble(ctx, user, a, append([]string{}, req.References...), prompt, selection, mode)
	if e != nil {
		return Turn{}, e
	}
	agent, e := materialize(dir, adapter, work, base, turnID)
	if e != nil {
		return Turn{}, e
	}
	if e = writeContext(dir, assembled); e != nil {
		return Turn{}, e
	}
	if e = r.o.Trust.Ensure(provider, rustutf8.Lossy([]byte(dir))); e != nil {
		slog.Warn("design assist trust", "provider", provider, "error", e)
	}
	fullPrompt := BuildPrompt(PromptInput{UserPrompt: prompt, Mode: mode, Title: a.Title, Studio: a.Studio, Adapter: adapter, References: assembled.Offered, Rules: assembled.Rules, Selection: selection})
	turn := newTurn(turnID, a, mode, "main", nil, provider, ptr(head.ID), assembled.Offered, assembled.Rules)
	ready := make(chan string, 1)
	job := turnJob{runtime: r, ws: ws, user: user, artifact: a, turnID: turnID, mode: mode, branch: "main", provider: provider, model: copyPtr(req.Model), existingSession: existing, adapter: adapter, dir: dir, agentPath: agent, workFile: copyPtr(work), baseDoc: append([]byte(nil), base...), baseSource: adapter.Source(base), baseVersion: ptr(head.ID), prompt: fullPrompt, userPrompt: prompt, offered: cloneOffered(assembled.Offered), ruleKeys: append([]string{}, turn.TeamRules...), brand: append(json.RawMessage(nil), assembled.Brand...), selection: append(json.RawMessage(nil), selection...), ready: ready}
	// Reserve the asynchronous owner before announcing starting. A Close racing
	// this handoff either refuses it or joins the complete worker and claim.
	jobCtx, finish, e := r.admit(context.WithoutCancel(ctx))
	if e != nil {
		return Turn{}, e
	}
	r.registry.put(turn)
	r.emitTurn(turn)
	transferred = true
	go func() { defer finish(); defer guard.Close(); r.runJob(jobCtx, job, guard.claim) }()
	timer := time.NewTimer(ReadyWait)
	defer timer.Stop()
	select {
	case <-ready:
	case <-timer.C:
	case <-ctx.Done():
		return Turn{}, ctx.Err()
	}
	if snapshot := r.registry.get(a.ID, turnID); snapshot != nil {
		return *snapshot, nil
	}
	return turn, nil
}
