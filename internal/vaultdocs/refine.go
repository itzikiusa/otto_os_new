package vaultdocs

import (
	"context"
	"fmt"
	"os"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/review"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"time"
)

type refineResult struct {
	response RefineResponse
	err      error
}

// Refine owns its turn independently of the requesting connection. A reset
// leaves the prior conversation inspectable and fences its late callbacks.
func (s *Service) Refine(ctx context.Context, u identity.User, workspace string, vaultID int64, req RefineRequest) (RefineResponse, error) {
	done, e := s.admitOperation()
	if e != nil {
		return RefineResponse{}, e
	}
	defer done()
	if e = s.checkRole(ctx, u, workspace, auth.Editor); e != nil {
		return RefineResponse{}, e
	}
	v, e := s.vault.GetScoped(ctx, workspace, vaultID)
	if e != nil {
		return RefineResponse{}, e
	}
	ws, e := workspaces.New(s.store).Get(ctx, workspace)
	if e != nil {
		return RefineResponse{}, e
	}
	note, e := s.vault.Note(ctx, workspace, vaultID, req.Path)
	if e != nil {
		return RefineResponse{}, e
	}
	key := refineKey{workspace, u.ID, vaultID, req.Path}
	binding := s.refineBinding(ctx, key)
	existing := binding.sessionID
	provider, e := s.resolver.Resolve(ctx, &ws, req.Provider)
	if e != nil {
		return RefineResponse{}, e
	}
	if existing != nil {
		session, e := s.manager.Get(ctx, *existing)
		switched := e != nil
		if e == nil {
			explicit := ""
			if req.Provider != nil {
				explicit = strings.TrimSpace(*req.Provider)
			}
			switched = session.WorkspaceID != workspace || session.CreatedBy != u.ID || (explicit != "" && explicit != session.Provider)
			if !switched {
				provider = session.Provider
			}
		}
		if switched {
			existing = nil
		}
	}
	if e = s.trust.Ensure(provider, v.RootPath); e != nil {
		s.logger.Warn("vault_docs: refine trust update failed", "provider", provider, "error", e)
	}
	names := []string{}
	if v.OKF {
		names = append(names, "okf-authoring")
	}
	var staged *contextengine.StagedSkillPackages
	if len(names) > 0 {
		staged = contextengine.StageSkillPackagesAtWithHome(s.library, names, transcript.JoinPath(s.contextRoot, "vault-docs-skills", "refine-"+core.NewID()), s.sourceHome)
	}
	fallback := SkillFallbacksWithHome(s.library, names, s.sourceHome)
	guidance := SkillGuidance(provider, staged, names, fallback)
	var content *string
	if existing == nil {
		content = &note.Raw
	}
	prompt := BuildRefinePrompt(req.Prompt, vaultID, req.Path, note.Meta.Hash, content, v.OKF, guidance)
	donePath := s.newDonePath()
	prompt += DoneMarkerPrompt(donePath)
	meta := orderedjson.New()
	meta.Set("source", "vault-docs")
	meta.Set("vault_id", vaultID)
	if req.Model != nil {
		meta.Set("model", *req.Model)
	}
	if dirs := review.ReviewSkillsExtraDirs(provider, StagedPackageRoot(staged)); dirs != nil {
		meta.Set("extra_dirs", dirs)
	}
	rawMeta, e := orderedjson.Marshal(meta)
	if e != nil {
		return RefineResponse{}, e
	}
	turnID := core.NewID()
	if e = s.claimRefinePreparation(key, binding.turnID, turnID); e != nil {
		return RefineResponse{}, e
	}
	run := Run{ID: turnID, WorkspaceID: workspace, VaultID: vaultID, Kind: "refine", Prompt: req.Prompt, NotePath: req.Path, State: "running", Agents: []Agent{{Index: 0, Name: "refine · " + provider, Provider: provider, Model: filterModel(req.Model), State: "running", SessionID: cloneString(existing), Drafts: []string{}}}, Summarizer: Summarizer{State: "skipped"}, Review: DefaultReview(), Written: []string{}, StartedAt: chronotime.Now().RFC3339()}
	if e = s.repo.Upsert(ctx, RunToRow(run)); e != nil {
		s.logger.Warn("vault_docs: persist refine turn", "run", turnID, "error", e)
	}
	var turnMu sync.Mutex
	turnSID := cloneString(existing)
	persister := newRunPersister(s.repo, func() *Run { turnMu.Lock(); defer turnMu.Unlock(); copy := cloneRun(run); return &copy }, s.logger)
	ch := make(chan refineResult, 1)
	// Preserve request authorization values without inheriting disconnects; the
	// owning service still cancels and joins every admitted turn during shutdown.
	taskCtx, taskCancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(s.ctx, taskCancel)
	if !s.spawn(func() {
		var result agentrun.TurnResult
		var turnErr error
		defer func() {
			if recovered := recover(); recovered != nil {
				turnErr = core.Error{Kind: core.Internal, Detail: fmt.Sprintf("refine turn panicked: %v", recovered)}
			}
			stop()
			taskCancel()
			_ = os.Remove(donePath)
			turnMu.Lock()
			ours := cloneString(turnSID)
			now := chronotime.Now().RFC3339()
			run.FinishedAt = &now
			if s.hostClosing.Load() {
				run.FinishedAt = nil
			} else if turnErr == nil {
				run.State = "done"
				run.Written = []string{req.Path}
				run.Agents[0].State = "done"
				run.Agents[0].SessionID = cloneString(&result.SessionID)
			} else {
				detail := turnErr.Error()
				run.State = "error"
				run.Error = &detail
				run.Agents[0].State = "error"
				run.Agents[0].Error = cloneString(&detail)
			}
			final := RunToRow(run)
			turnMu.Unlock()
			s.updateRefineEntry(key, turnID, ours, true)
			ack := make(chan struct{})
			if persister.signal(ack) {
				timer := time.NewTimer(10 * time.Second)
				select {
				case <-ack:
					timer.Stop()
				case <-timer.C:
				}
			}
			finalCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if e := s.repo.Upsert(finalCtx, final); e != nil {
				s.logger.Warn("vault_docs: persist terminal refine turn", "run", turnID, "error", e)
			}
			cancel()
			persister.close()
			ch <- refineResult{response: RefineResponse{SessionID: result.SessionID, Reply: result.Reply}, err: turnErr}
		}()
		grant, release, e := s.vaultTurnContext(taskCtx, workspace, v)
		if e != nil {
			turnErr = e
			return
		}
		defer release()
		result, turnErr = s.turns.RunOwnedSessionTurnWith(grant, ws, u, agentrun.TurnRequest{ExistingSessionID: existing, Title: "Vault refine: " + req.Path, CWD: v.RootPath, Provider: provider, Meta: rawMeta, Prompt: prompt, StuckAfter: agentrun.StuckIdle, OnReady: func(sid string) {
			turnMu.Lock()
			turnSID = cloneString(&sid)
			run.Agents[0].SessionID = cloneString(&sid)
			turnMu.Unlock()
			s.updateRefineEntry(key, turnID, &sid, false)
			persister.signal(nil)
		}}, agentrun.TurnOptions{DoneFile: &donePath, DoneFileValidator: ValidDoneMarker, KillOnStall: true})
	}) {
		stop()
		taskCancel()
		persister.close()
		s.updateRefineEntry(key, turnID, nil, true)
		return RefineResponse{}, core.Error{Kind: core.Internal, Detail: "vault docs service closed"}
	}
	select {
	case out := <-ch:
		return out.response, out.err
	case <-ctx.Done():
		return RefineResponse{}, ctx.Err()
	}
}
func filterModel(p *string) *string {
	if p == nil || strings.TrimSpace(*p) == "" {
		return nil
	}
	return cloneString(p)
}
