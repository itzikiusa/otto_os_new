package canvas

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/excalidraw"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const CanvasStuckAfter = 10 * time.Hour

type AssistReq struct {
	Prompt      string  `json:"prompt"`
	Mode        *string `json:"mode"`
	WorkspaceID *string `json:"workspace_id"`
}
type AssistOptions struct {
	Repo       *Repo
	Manager    *sessionmanager.Manager
	Runs       *agentrun.Service
	Workspaces *workspaces.Repo
	Providers  *providerresolve.Resolver
	Trust      *sessionmanager.TrustStore
	Roles      *access.RoleChecker
	Events     *events.Bus
	DataDir    string
}

// Assist owns admitted operations and preview cleanup. Runner startup workers
// remain owned by the borrowed shared Runs and must be joined by its host before
// manager/store shutdown, including startup abandoned by a canceled turn.
type Assist struct {
	o         AssistOptions
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	closed    bool
	ops       sync.WaitGroup
	closeOnce sync.Once
}

func NewAssist(parent context.Context, o AssistOptions) (*Assist, error) {
	if parent == nil || o.Repo == nil || o.Manager == nil || o.Runs == nil || o.Workspaces == nil || o.Providers == nil || o.Trust == nil || o.Roles == nil || o.Events == nil || o.DataDir == "" {
		return nil, errors.New("Canvas assist requires actual lifetime, repository, manager, agent runner, workspaces, provider resolver, trust, roles, events and data directory")
	}
	ctx, cancel := context.WithCancel(parent)
	return &Assist{o: o, ctx: ctx, cancel: cancel}, nil
}
func (s *Assist) admit(ctx context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "Canvas assist service is closed"}
	}
	s.ops.Add(1)
	s.mu.Unlock()
	child, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	return child, func() { stop(); cancel(); s.ops.Done() }, nil
}
func (s *Assist) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() { s.mu.Lock(); s.closed = true; s.cancel(); s.mu.Unlock(); s.ops.Wait() })
}
func (s *Assist) Stop(ctx context.Context, user identity.User, id string) (bool, error) {
	ctx, done, e := s.admit(ctx)
	if e != nil {
		return false, e
	}
	defer done()
	scene, e := s.o.Repo.Get(ctx, id)
	if e != nil {
		return false, e
	}
	if scene == nil {
		return false, absent(id)
	}
	if e = s.o.Roles.Check(ctx, user, scene.WorkspaceID, "editor"); e != nil {
		return false, e
	}
	return canvasSceneSlots.Stop(scene.ID), nil
}
func (s *Assist) Scene(ctx context.Context, user identity.User, id string, req AssistReq) (AssistResult, error) {
	ctx, done, e := s.admit(ctx)
	if e != nil {
		return AssistResult{}, e
	}
	defer done()
	scene, e := s.o.Repo.Get(ctx, id)
	if e != nil {
		return AssistResult{}, e
	}
	if scene == nil {
		return AssistResult{}, absent(id)
	}
	if e = s.o.Roles.Check(ctx, user, scene.WorkspaceID, "editor"); e != nil {
		return AssistResult{}, e
	}
	ws, e := s.o.Workspaces.Get(ctx, scene.WorkspaceID)
	if e != nil {
		return AssistResult{}, e
	}
	doc, _ := orderedjson.Decode([]byte(scene.DocJSON))
	format := docFormat(doc)
	current := currentSource(doc, format)
	dir, ok := confineSceneDir(canvasFileJoin(s.o.DataDir, "canvas"), scene.ID)
	if !ok {
		return AssistResult{}, core.Error{Kind: core.Invalid, Detail: "unsafe canvas scene id " + scene.ID}
	}
	if e = os.MkdirAll(dir, 0777); e != nil {
		return AssistResult{}, core.Error{Kind: core.Internal, Detail: "canvas scratch dir: " + canvasIOError(e)}
	}
	view := current
	keep := excalidraw.Keep{}
	if format == "excalidraw" {
		view, keep = excalidraw.Split(current)
	}
	claim := canvasSceneSlots.Claim(scene.ID)
	if claim == nil {
		return AssistResult{}, core.Error{Kind: core.Conflict, Detail: "an Ask AI turn is already running on this canvas"}
	}
	defer claim.Close()
	target := &sceneTurn{service: s, scene: *scene, ws: ws, user: user, request: req.Prompt, dir: dir, path: canvasFileJoin(dir, fileName(format)), doc: doc, format: format, current: current, view: view, keep: keep}
	outcome := agentrun.RunAssistJob[sceneProposal, AssistResult](ctx, s.o.Runs, target, claim)
	switch outcome.Kind {
	case agentrun.AssistApplied:
		return *outcome.Applied, nil
	case agentrun.AssistStopped:
		// Stop restores the persisted human document even when the request owner
		// canceled; this admitted cleanup is joined before the service closes.
		fresh, result, e := stoppedDocument(context.WithoutCancel(ctx), s.o.Repo, scene.ID, dir)
		if e != nil {
			return AssistResult{}, e
		}
		s.publishDoc(scene.WorkspaceID, scene.ID, fresh)
		return result, nil
	default:
		return AssistResult{}, outcome.Err
	}
}
func (s *Assist) publishDoc(workspace, id string, doc any) {
	raw, e := orderedjson.Marshal(doc)
	if e == nil {
		_, _ = s.o.Events.Publish(events.CanvasUpdated{WorkspaceID: workspace, SceneID: id, Doc: json.RawMessage(raw)})
	}
}

type sceneProposal struct{ source, note string }
type sceneTurn struct {
	service               *Assist
	scene                 Scene
	ws                    workspaces.Workspace
	user                  identity.User
	request, dir, path    string
	doc                   any
	format, current, view string
	keep                  excalidraw.Keep
}

var _ agentrun.AssistTarget[sceneProposal, AssistResult] = (*sceneTurn)(nil)

func (t *sceneTurn) BusyKey() string { return t.scene.ID }
func (t *sceneTurn) Load(context.Context) error {
	if e := writeSceneSource(t.path, t.view); e != nil {
		return e
	}
	if e := t.service.o.Trust.Ensure(t.scene.Provider, t.dir); e != nil {
		slog.Warn("canvas trust setup failed", "error", e)
	}
	return nil
}
func (t *sceneTurn) Prompt() string {
	return buildAssistPrompt(t.request, t.format, fileName(t.format), t.view)
}
func (t *sceneTurn) Turn(prompt string) agentrun.AgentTurn {
	meta, _ := json.Marshal(struct {
		Source string `json:"source"`
		Scene  string `json:"scene_id"`
	}{"canvas_assist", t.scene.ID})
	return agentrun.AgentTurn{Workspace: t.ws, User: t.user, Request: agentrun.TurnRequest{ExistingSessionID: t.scene.SessionID, Title: "Canvas: " + t.scene.Title, CWD: t.dir, Provider: t.scene.Provider, Meta: meta, Prompt: prompt, StuckAfter: CanvasStuckAfter}}
}
func (t *sceneTurn) TurnCap() *time.Duration { return nil }
func (t *sceneTurn) Live() agentrun.AssistLive {
	return agentrun.AssistLive{Path: &t.path, Cap: SceneBodyLimit, Base: []byte(t.view), Every: agentrun.LivePoll}
}
func (t *sceneTurn) OnLive(raw []byte) {
	if utf8.Valid(raw) {
		t.service.publishDoc(t.scene.WorkspaceID, t.scene.ID, buildDoc(t.doc, t.format, excalidraw.Merge(string(raw), t.keep)))
	}
}
func (t *sceneTurn) Remember(ctx context.Context, id string, ok bool) {
	if ok {
		rememberSession(ctx, t.service.o.Repo, t.scene, id)
	}
}
func (t *sceneTurn) Parse(_ context.Context, reply string) (sceneProposal, error) {
	parsed := parseAssist(reply)
	resolved, e := resolveSource(t.path, t.view, t.format, parsed)
	if e != nil {
		return sceneProposal{}, e
	}
	source := t.current
	if strings.TrimSpace(resolved) != strings.TrimSpace(t.view) {
		source = excalidraw.Merge(resolved, t.keep)
	}
	return sceneProposal{source, parsed.Note}, nil
}
func (t *sceneTurn) Apply(ctx context.Context, p sceneProposal, _ string) (AssistResult, error) {
	if p.source != t.current {
		_, _ = t.service.o.Repo.Snapshot(ctx, t.scene.ID, "agent", &t.user.ID, nil)
	}
	doc, e := commitAssistDoc(ctx, t.service.o.Repo, t.scene, t.current, buildDoc(t.doc, t.format, p.source), &p.note)
	if e != nil {
		return AssistResult{}, e
	}
	source := currentSource(doc, docFormat(doc))
	t.service.publishDoc(t.scene.WorkspaceID, t.scene.ID, doc)
	return resultFor(t.format, source, p.note), nil
}
func (t *sceneTurn) Report(state agentrun.AssistState) {
	if state.Kind == agentrun.AssistRunning && state.SessionID != nil {
		_, _ = t.service.o.Events.Publish(events.CanvasSessionStarted{WorkspaceID: t.scene.WorkspaceID, SceneID: t.scene.ID, SessionID: *state.SessionID})
	}
}

func (s *Assist) Preview(ctx context.Context, user identity.User, req AssistReq) (AssistResult, error) {
	ctx, done, e := s.admit(ctx)
	if e != nil {
		return AssistResult{}, e
	}
	defer done()
	if req.WorkspaceID == nil {
		return AssistResult{}, core.Error{Kind: core.Invalid, Detail: "workspace_id is required for preview"}
	}
	if e = s.o.Roles.Check(ctx, user, *req.WorkspaceID, "editor"); e != nil {
		return AssistResult{}, e
	}
	ws, e := s.o.Workspaces.Get(ctx, *req.WorkspaceID)
	if e != nil {
		return AssistResult{}, e
	}
	root := canvasFileJoin(canvasFileJoin(s.o.DataDir, "canvas"), "preview")
	dir := canvasFileJoin(root, core.NewID())
	if e = os.MkdirAll(dir, 0777); e != nil {
		return AssistResult{}, core.Error{Kind: core.Internal, Detail: "canvas preview dir: " + canvasIOError(e)}
	}
	var mu sync.Mutex
	var sid string
	closed := false
	defer func() {
		mu.Lock()
		closed = true
		id := sid
		mu.Unlock()
		if id != "" {
			_ = s.o.Runs.KillSession(context.WithoutCancel(ctx), id)
		}
		_ = os.RemoveAll(dir)
	}()
	provider, e := s.o.Providers.Resolve(ctx, &ws, nil)
	if e != nil {
		return AssistResult{}, e
	}
	trust := sessionmanager.ScratchTrustTarget(provider, root, dir)
	if e = s.o.Trust.Ensure(provider, trust); e != nil {
		slog.Warn("canvas preview trust setup failed", "error", e)
	}
	// Preview owns this scratch tree. Join this turn's startup/cleanup before
	// removing it; source scene jobs keep their separate resumable drop policy.
	result, e := s.o.Runs.RunOwnedAgentTurn(ctx, agentrun.AgentTurn{Workspace: ws, User: user, Request: agentrun.TurnRequest{Title: "Canvas: preview", CWD: dir, Provider: provider, Prompt: buildAssistPrompt(req.Prompt, "mermaid", "canvas.mermaid", "flowchart TD\n"), Meta: json.RawMessage(`{"source":"canvas_assist_preview"}`), StuckAfter: CanvasStuckAfter, OnReady: func(id string) {
		mu.Lock()
		defer mu.Unlock()
		if !closed {
			sid = id
		}
	}}})
	if e != nil {
		return AssistResult{}, e
	}
	parsed := parseAssist(result.Reply)
	src := ""
	if parsed.Mermaid != nil {
		src = *parsed.Mermaid
	}
	return resultFor("mermaid", src, parsed.Note), nil
}
