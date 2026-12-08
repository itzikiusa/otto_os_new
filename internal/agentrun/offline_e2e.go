package agentrun

import (
	"context"
	"os"
	"otto/internal/core"
	"otto/internal/e2eprotocol"
	"otto/internal/sessionmanager"
)

type ServiceOptions struct {
	OfflineE2E bool
	TempDir    string
}

func NewServiceWithOptions(manager *sessionmanager.Manager, options ServiceOptions) *Service {
	if options.OfflineE2E && options.TempDir == "" {
		options.TempDir = os.TempDir()
	}
	return &Service{manager: manager, options: options}
}
func (s *Service) runOfflineE2E(ctx context.Context, req TurnRequest, opts TurnOptions) (TurnResult, error) {
	if e := ctx.Err(); e != nil {
		return TurnResult{}, stopped()
	}
	if e := e2eprotocol.WriteVaultArtifacts(req.Prompt, opts.DoneFile, s.options.TempDir); e != nil {
		return TurnResult{}, core.Error{Kind: core.Internal, Detail: "offline agent artifacts: " + e.Error()}
	}
	sid := ""
	if req.ExistingSessionID != nil {
		sid = *req.ExistingSessionID
	} else {
		sid = core.NewID()
	}
	if e := ctx.Err(); e != nil {
		return TurnResult{}, stopped()
	}
	if req.OnReady != nil {
		req.OnReady(sid)
	}
	return TurnResult{Reply: e2eprotocol.Reply(req.Prompt), SessionID: sid}, nil
}
