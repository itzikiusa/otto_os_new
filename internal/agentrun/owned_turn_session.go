package agentrun

import (
	"context"
	"otto/internal/pty"
)

func (s *Service) turnCurrent(ctx context.Context, opts TurnOptions) error {
	if opts.original != nil {
		return s.manager.OwnedTurnCurrent(ctx, opts.original)
	}
	return nil
}
func (s *Service) turnHandle(ctx context.Context, id string, opts TurnOptions) *pty.Handle {
	if opts.original != nil {
		h, _ := s.manager.OwnedTurnHandle(ctx, opts.original)
		return h
	}
	return s.manager.LiveHandle(id)
}
func (s *Service) turnArtifact(ctx context.Context, id string, opts TurnOptions) *string {
	if opts.original != nil {
		path, _ := s.manager.OwnedActivityArtifact(ctx, opts.original)
		return path
	}
	return s.manager.ActivityArtifact(ctx, id)
}
func (s *Service) turnTreeActive(ctx context.Context, id string, opts TurnOptions) bool {
	if opts.original != nil {
		active, _ := s.manager.OwnedTreeActive(ctx, opts.original)
		return active
	}
	return s.manager.TreeActive(ctx, id)
}
func (s *Service) submitTurnPrompt(ctx context.Context, id, prompt string, opts TurnOptions) bool {
	if opts.original != nil {
		return s.manager.SubmitOwnedPrompt(ctx, opts.original, prompt)
	}
	return s.manager.SubmitPrompt(ctx, id, prompt)
}
func (s *Service) recordTurnUserMessage(ctx context.Context, id, prompt string, opts TurnOptions) error {
	if opts.original != nil {
		return s.manager.RecordOwnedUserMessage(ctx, opts.original, prompt)
	}
	s.manager.RecordUserMessage(ctx, id, prompt)
	return nil
}
