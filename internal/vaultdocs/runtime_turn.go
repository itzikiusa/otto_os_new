package vaultdocs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/review"
	"otto/internal/transcript"
	"otto/internal/vault"
	"otto/internal/workspaces"
	"strings"
)

type writerSpec struct {
	provider string
	model    *string
}
type authorRole struct {
	summarizer bool
	index      uint
}

func (role authorRole) setSession(run *Run, sid string, starting bool) {
	if role.summarizer {
		if starting {
			run.Summarizer.State = "running"
		}
		run.Summarizer.SessionID = &sid
		return
	}
	if role.index < uint(len(run.Agents)) {
		a := &run.Agents[role.index]
		if starting {
			a.State = "running"
		}
		a.SessionID = &sid
	}
}

type authorTurn struct {
	service                        *Service
	workspace                      workspaces.Workspace
	user                           identity.User
	vault                          vault.VaultRec
	runID, title, provider, prompt string
	meta                           json.RawMessage
	results                        *string
	role                           authorRole
}

func (t authorTurn) run(ctx context.Context) (struct{}, error) {
	s := t.service
	turnCtx, release, e := s.vaultTurnContext(ctx, t.workspace.ID, t.vault)
	if e != nil {
		return struct{}{}, e
	}
	defer release()
	donePath := s.newDonePath()
	defer os.Remove(donePath)
	result, e := s.turns.RunOwnedSessionTurnWith(turnCtx, t.workspace, t.user, agentrun.TurnRequest{Title: t.title, CWD: t.vault.RootPath, Provider: t.provider, Meta: t.meta, Prompt: t.prompt + DoneMarkerPrompt(donePath), StuckAfter: agentrun.StuckIdle, OnReady: func(sid string) {
		s.withRun(t.runID, func(r *Run) { t.role.setSession(r, sid, true) })
		s.persist(t.runID)
	}}, agentrun.TurnOptions{DoneFile: &donePath, DoneFileValidator: ValidDoneMarker, KillOnStall: true})
	if e != nil {
		return struct{}{}, e
	}
	if t.results != nil {
		if e = RequireAuthorResults(*t.results); e != nil {
			return struct{}{}, e
		}
	}
	s.withRun(t.runID, func(r *Run) { t.role.setSession(r, result.SessionID, false) })
	return struct{}{}, nil
}
func (s *Service) newDonePath() string {
	return transcript.JoinPath(s.tempDir, "otto-vaultdocs-done-"+core.NewID()+".json")
}
func runtimeSpawnDeath(e error) bool {
	return e != nil && (strings.Contains(e.Error(), "vanished") || strings.Contains(e.Error(), "exited"))
}
func authorMeta(vaultID int64, runID string, spec writerSpec, bundle *contextengine.StagedSkillPackages) json.RawMessage {
	meta := map[string]any{"source": "vault-docs", "vault_id": vaultID, "run_id": runID}
	if spec.model != nil {
		meta["model"] = *spec.model
	}
	if dirs := review.ReviewSkillsExtraDirs(spec.provider, StagedPackageRoot(bundle)); dirs != nil {
		meta["extra_dirs"] = dirs
	}
	raw, _ := orderedjson.Marshal(meta)
	return raw
}
func (s *Service) writerControl(runID string) *agentrun.SlotControl {
	cancelled, retries := s.runControl(runID)
	ctl := agentrun.NewSlotControl(retries, cancelled.Load, MaxUserRetries, func(slot agentrun.Slot, state agentrun.SlotState) {
		s.withRun(runID, func(r *Run) { landAuthorState(r, slot, state) })
		s.persist(runID)
	})
	ctl.MaxAutoRetries, ctl.Transient, ctl.Wait = MaxAutoRetries, runtimeSpawnDeath, agentrun.RetryWhileOpen
	ctl.WhileOpen = func(slot agentrun.Slot) bool {
		return slot.Kind == agentrun.ReviewerSlot && s.writersStageOpen(runID, slot.Index)
	}
	return ctl
}

// Artifacts are exclusive new run-owned files. If an unexpected file already
// occupies the generated name, preserve it and surface the failed stage.
func runtimeCreateArtifact(path string) error {
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	return f.Close()
}
func runtimeErrorString(e error) *string {
	if e == nil {
		return nil
	}
	v := e.Error()
	return &v
}
func runtimeText(s string) *string                     { return &s }
func runtimeArtifactError(label string, e error) error { return fmt.Errorf("%s: %w", label, e) }
