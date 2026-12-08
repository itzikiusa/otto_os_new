package product

import (
	"context"
	"strings"

	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
)

func (d *DiscoveryChat) sendMessage(ctx context.Context, user identity.User, id string, req SendDiscoveryChatRequest) (DiscoveryChatTurnResponse, error) {
	var zero DiscoveryChatTurnResponse
	chat, e := d.chat(ctx, user, id, auth.Editor)
	if e != nil {
		return zero, e
	}
	storyTurn, e := ClaimStoryTurn(ctx, chat.StoryID)
	if e != nil {
		return zero, e
	}
	defer storyTurn.Close()
	turn, e := claimStudioTurn("discovery", chat.WorkspaceID, id, req.TurnID)
	if e != nil {
		return zero, e
	}
	defer turn.Close()
	chat, e = d.chat(ctx, user, id, auth.Editor)
	if e != nil {
		return zero, e
	}
	contextBundle := d.assembleContext(ctx, chat.StoryID)
	meta := orderedjson.New()
	meta.Set("context", contextBundle)
	audit, e := orderedjson.Marshal(meta)
	if e != nil {
		return zero, e
	}
	auditText := string(audit)
	userMessage, e := d.repo().AddDiscoveryChatMessage(ctx, productrepo.NewDiscoveryChatMessage{ChatID: id, Role: "user", Body: req.Body, MetaJSON: &auditText})
	if e != nil {
		return zero, e
	}
	prompt := buildDiscoveryChatPrompt(contextBundle, nil, req.Body)
	ws, e := d.workspaces.Get(ctx, chat.WorkspaceID)
	if e != nil {
		return zero, e
	}
	provider, e := d.options.Providers.Resolve(ctx, &ws, req.Provider)
	if e != nil {
		return zero, e
	}
	metadata := orderedjson.New()
	metadata.Set("source", "discovery_chat")
	metadata.Set("story_id", chat.StoryID)
	metadata.Set("chat_id", id)
	if req.Model != nil && strings.TrimSpace(*req.Model) != "" {
		metadata.Set("model", strings.TrimSpace(*req.Model))
	}
	wire, e := orderedjson.Marshal(metadata)
	if e != nil {
		return zero, e
	}
	if e = turn.CheckRunning(); e != nil {
		return zero, e
	}
	runCtx, cancel := context.WithCancel(ctx)
	joined := make(chan struct{})
	deleting := StoryCancellation(chat.StoryID)
	select {
	case <-deleting:
		turn.running.cancelOnce.Do(func() { close(turn.running.cancel) })
		cancel()
	default:
	}
	select {
	case <-turn.Cancelled():
		cancel()
	default:
	}
	go func() {
		defer close(joined)
		select {
		case <-turn.Cancelled():
			cancel()
		case <-deleting:
			turn.running.cancelOnce.Do(func() { close(turn.running.cancel) })
			cancel()
		case <-runCtx.Done():
		}
	}()
	defer func() { cancel(); <-joined }()
	if _, e = d.prepareDiscoveryRoot(runCtx, chat); e != nil {
		return zero, e
	}
	managedCtx, releaseRoot, e := d.discoveryTurnContext(runCtx, chat)
	if e != nil {
		return zero, e
	}
	defer releaseRoot()
	result, e := d.options.Runtime.options.Host.options.Turns.RunOwnedAgentTurn(managedCtx, agentrun.AgentTurn{Workspace: ws, User: user, Request: agentrun.TurnRequest{ExistingSessionID: chat.SessionID, Title: "Discovery: " + chat.Title, CWD: chat.CWD, Provider: provider, Meta: wire, Prompt: prompt, StuckAfter: agentrun.StuckIdle}})
	releaseRoot()
	cancel()
	<-joined
	select {
	case <-deleting:
		turn.running.cancelOnce.Do(func() { close(turn.running.cancel) })
	default:
	}
	if e != nil {
		return zero, e
	}
	if e = turn.CheckRunning(); e != nil {
		return zero, e
	}
	return d.persistReply(ctx, chat, userMessage, result)
}
func (d *DiscoveryChat) persistReply(ctx context.Context, chat productrepo.DiscoveryChat, user productrepo.DiscoveryChatMessage, result agentrun.TurnResult) (DiscoveryChatTurnResponse, error) {
	if discoverySessionLinkChanged(chat.SessionID, result.SessionID) {
		if e := d.repo().SetDiscoveryChatSession(ctx, chat.ID, result.SessionID); e != nil {
			return DiscoveryChatTurnResponse{}, e
		}
	}
	markdown, actions := splitDiscoveryActions(result.Reply)
	agent, e := d.repo().AddDiscoveryChatMessage(ctx, productrepo.NewDiscoveryChatMessage{ChatID: chat.ID, Role: "agent", Body: markdown, ActionsJSON: actions})
	return DiscoveryChatTurnResponse{user, agent}, e
}
