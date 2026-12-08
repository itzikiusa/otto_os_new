package product

import (
	"context"
	"encoding/json"
	"otto/internal/agentrun"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/productrepo"
	"otto/internal/rustutf8"
	"otto/internal/workspaces"
	"strings"
	"time"
	"unicode/utf8"
)

type mockupTurn struct {
	owner     *MockupAssist
	story     productrepo.ProductStory
	ws        workspaces.Workspace
	user      identity.User
	att       productrepo.ProductAttachment
	format    DesignFormat
	current   string
	sessionID *string
	provider  string
	request   MockupAssistRequest
	dir, file string
}

func (t *mockupTurn) BusyKey() string { return t.att.ID }
func (t *mockupTurn) Load(context.Context) error {
	if e := writeMockupSource(t.file, []byte(t.current)); e != nil {
		return e
	}
	_ = t.owner.options.Runtime.trust.Ensure(t.provider, rustutf8.Lossy([]byte(t.dir)))
	return nil
}
func (t *mockupTurn) Prompt() string {
	return mockupPrompt(t.request.Prompt, t.format, t.format.FileName(), t.current, t.story.Title)
}
func (t *mockupTurn) Turn(prompt string) agentrun.AgentTurn {
	meta := map[string]any{"source": "mockup_assist", "story_id": t.story.ID, "attachment_id": t.att.ID}
	if t.request.Model != nil && strings.TrimSpace(*t.request.Model) != "" {
		meta["model"] = strings.TrimSpace(*t.request.Model)
	}
	raw, _ := json.Marshal(meta)
	return agentrun.AgentTurn{Workspace: t.ws, User: t.user, Request: agentrun.TurnRequest{ExistingSessionID: t.sessionID, Title: "Mockup: " + t.story.Title, CWD: rustutf8.Lossy([]byte(t.dir)), Provider: t.provider, Meta: raw, Prompt: prompt, StuckAfter: agentrun.StuckIdle}}
}
func (t *mockupTurn) TurnCap() *time.Duration { return nil }
func (t *mockupTurn) Live() agentrun.AssistLive {
	return agentrun.AssistLive{Path: &t.file, Cap: AttachmentMaxRawBytes, Base: []byte(t.current)}
}
func (t *mockupTurn) emit(b []byte) {
	_, _ = t.owner.options.Media.options.Events.Publish(events.MockupUpdated{WorkspaceID: t.story.WorkspaceID, StoryID: t.story.ID, AttachmentID: t.att.ID, Format: t.format.String(), Content: AttachmentEventContent(t.format.MIME(), b)})
}
func (t *mockupTurn) OnLive(b []byte) {
	if !utf8.Valid(b) {
		return
	}
	if t.format == DesignScene3D {
		if _, e := designhall.ParseScene3D(b); e != nil {
			return
		}
	}
	t.emit(b)
}
func (t *mockupTurn) Remember(context.Context, string, bool) {}
func (t *mockupTurn) Parse(_ context.Context, reply string) ([]byte, error) {
	source := resolveMockupSource(t.file, t.current, t.format, reply)
	if t.format == DesignScene3D {
		if _, e := designhall.ParseScene3D([]byte(source)); e != nil {
			source = t.current
		}
	}
	return []byte(source), nil
}
func (t *mockupTurn) Apply(ctx context.Context, b []byte, sid string) (productrepo.ProductAttachment, error) {
	raw, _ := json.Marshal(map[string]any{"assist_session_id": sid, "format": t.format.String(), "group": t.format.DefaultGroup()})
	meta := string(raw)
	a, e := t.owner.options.Media.PublishContent(ctx, t.att, b, true, &meta)
	if e == nil {
		t.emit(b)
	}
	return a, e
}
func (t *mockupTurn) Report(s agentrun.AssistState) {
	if s.Kind == agentrun.AssistRunning && s.SessionID != nil {
		_, _ = t.owner.options.Media.options.Events.Publish(events.MockupSessionStarted{WorkspaceID: t.story.WorkspaceID, StoryID: t.story.ID, AttachmentID: t.att.ID, SessionID: *s.SessionID})
	}
}

type mockupOwnedRunner struct{ runs *agentrun.Service }

func (o mockupOwnedRunner) RunAgentTurn(ctx context.Context, t agentrun.AgentTurn) (agentrun.TurnResult, error) {
	return o.runs.RunOwnedAgentTurn(ctx, t)
}
func (o mockupOwnedRunner) KillSession(ctx context.Context, id string) error {
	return o.runs.KillSession(ctx, id)
}

var _ agentrun.AssistTarget[[]byte, productrepo.ProductAttachment] = (*mockupTurn)(nil)
