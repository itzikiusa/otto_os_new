package vaultdocs

import (
	"context"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
)

type refineKey struct {
	workspace, creator string
	vaultID            int64
	path               string
}
type refineEntry struct {
	sessionID *string
	running   bool
	turnID    string
}

// Preparation may read notes, resolve a provider and stage trust/skills before
// it admits a turn. A reset must fence that interval as well as late callbacks.
func (s *Service) claimRefinePreparation(key refineKey, generation, turnID string) error {
	s.refineMu.Lock()
	defer s.refineMu.Unlock()
	if s.hostClosing.Load() || s.ctx.Err() != nil {
		return core.Error{Kind: core.Internal, Detail: "vault docs service closed"}
	}
	if s.refines == nil {
		s.refines = map[refineKey]refineEntry{}
	}
	entry := s.refines[key]
	if entry.running {
		return core.Error{Kind: core.Conflict, Detail: "a refine turn is already running for this note"}
	}
	if entry.turnID != generation {
		return core.Error{Kind: core.Conflict, Detail: "the refine session changed while preparing this turn; retry the request"}
	}
	entry.running = true
	entry.turnID = turnID
	s.refines[key] = entry
	return nil
}

func (s *Service) updateRefineEntry(key refineKey, turnID string, session *string, finished bool) {
	s.refineMu.Lock()
	defer s.refineMu.Unlock()
	entry, ok := s.refines[key]
	if !ok || entry.turnID != turnID {
		return
	}
	if session != nil {
		entry.sessionID = cloneString(session)
	}
	if finished {
		entry.running = false
	}
	s.refines[key] = entry
}
func (s *Service) rehydrateRefineSession(ctx context.Context, vaultID int64, path, workspace, creator string) *string {
	row, e := s.repo.LatestRefineForNoteScoped(ctx, vaultID, path, workspace, creator)
	if e != nil || row == nil {
		return nil
	}
	var run Run
	if e = run.UnmarshalJSON([]byte(row.Payload)); e != nil || len(run.Agents) == 0 || run.Agents[0].SessionID == nil {
		return nil
	}
	session, e := s.manager.Get(ctx, *run.Agents[0].SessionID)
	if e != nil || session.WorkspaceID != workspace || session.CreatedBy != creator {
		return nil
	}
	return cloneString(&session.ID)
}
func (s *Service) refineBinding(ctx context.Context, key refineKey) refineEntry {
	s.refineMu.Lock()
	entry, bound := s.refines[key]
	entry.sessionID = cloneString(entry.sessionID)
	s.refineMu.Unlock()
	if bound || entry.sessionID != nil || entry.running {
		return entry
	}
	sid := s.rehydrateRefineSession(ctx, key.vaultID, key.path, key.workspace, key.creator)
	if sid != nil {
		s.refineMu.Lock()
		if s.refines == nil {
			s.refines = map[refineKey]refineEntry{}
		}
		if current, present := s.refines[key]; present {
			entry = current
		} else {
			entry = refineEntry{sessionID: sid}
			s.refines[key] = entry
		}
		entry.sessionID = cloneString(entry.sessionID)
		s.refineMu.Unlock()
	}
	return entry
}
func (s *Service) RefineSession(ctx context.Context, u identity.User, workspace string, vaultID int64, path string) (RefineSessionResponse, error) {
	done, e := s.admitOperation()
	if e != nil {
		return RefineSessionResponse{}, e
	}
	defer done()
	if e = s.checkRole(ctx, u, workspace, auth.Viewer); e != nil {
		return RefineSessionResponse{}, e
	}
	if _, e = s.vault.GetScoped(ctx, workspace, vaultID); e != nil {
		return RefineSessionResponse{}, e
	}
	entry := s.refineBinding(ctx, refineKey{workspace, u.ID, vaultID, path})
	return RefineSessionResponse{SessionID: entry.sessionID, Running: entry.running}, nil
}
func (s *Service) ResetRefineSession(ctx context.Context, u identity.User, workspace string, vaultID int64, path string) (RefineSessionResponse, error) {
	done, e := s.admitOperation()
	if e != nil {
		return RefineSessionResponse{}, e
	}
	defer done()
	if e = s.checkRole(ctx, u, workspace, auth.Editor); e != nil {
		return RefineSessionResponse{}, e
	}
	if _, e = s.vault.GetScoped(ctx, workspace, vaultID); e != nil {
		return RefineSessionResponse{}, e
	}
	s.refineMu.Lock()
	if s.refines == nil {
		s.refines = map[refineKey]refineEntry{}
	}
	s.refines[refineKey{workspace, u.ID, vaultID, path}] = refineEntry{turnID: core.NewID()}
	s.refineMu.Unlock()
	return RefineSessionResponse{}, nil
}
