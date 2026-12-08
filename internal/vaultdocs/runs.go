package vaultdocs

import (
	"context"
	"fmt"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"sort"
)

func docsRunMissing(id string) error {
	return core.Error{Kind: core.NotFound, Detail: "docs run " + id}
}
func (s *Service) GetRun(ctx context.Context, u identity.User, id string) (Run, error) {
	done, e := s.admitOperation()
	if e != nil {
		return Run{}, e
	}
	defer done()
	run, ok := s.snapshot(id)
	if !ok {
		row, e := s.repo.Get(ctx, id)
		if e != nil {
			return Run{}, e
		}
		if row == nil {
			return Run{}, docsRunMissing(id)
		}
		run, e = RowToRun(*row)
		if e != nil {
			return Run{}, docsRunMissing(id)
		}
	}
	if e := s.checkRole(ctx, u, run.WorkspaceID, auth.Viewer); e != nil {
		return Run{}, e
	}
	return run, nil
}
func (s *Service) ResolveRun(ctx context.Context, u identity.User, id, outcome string) (Run, error) {
	done, e := s.admitOperation()
	if e != nil {
		return Run{}, e
	}
	defer done()
	resolved := ""
	switch outcome {
	case "ok":
		resolved = "resolved_ok"
	case "fixed":
		resolved = "resolved_fixed"
	default:
		return Run{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("outcome must be `ok` or `fixed`, got `%s`", outcome)}
	}
	// A retained terminal entry may still be draining its final write. Serialize
	// user disposition with finalize/delete so neither can restore stale findings.
	s.runsMu.Lock()
	entry := s.runs[id]
	s.runsMu.Unlock()
	if entry != nil {
		entry.finalMu.Lock()
		defer entry.finalMu.Unlock()
	}
	row, e := s.repo.Get(ctx, id)
	if e != nil {
		return Run{}, e
	}
	if row == nil {
		return Run{}, docsRunMissing(id)
	}
	run, e := RowToRun(*row)
	if e != nil {
		return Run{}, core.Error{Kind: core.Internal, Detail: "unparseable run " + id}
	}
	if e = s.checkRole(ctx, u, run.WorkspaceID, auth.Editor); e != nil {
		return Run{}, e
	}
	if run.State != "done_with_findings" {
		return Run{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("only a done_with_findings run can be resolved (state: %s)", run.State)}
	}
	// This terminal transition is authorized above. Joining its old writer is
	// essential: an already captured snapshot must settle before the manual row.
	if entry != nil && entry.persist != nil {
		entry.persist.close()
	}
	run.State = "done"
	run.Review.Outcome = &resolved
	if e = s.repo.Upsert(ctx, RunToRow(run)); e != nil {
		return Run{}, e
	}
	// withRun deliberately fences terminal worker callbacks. Manual resolution
	// is the one explicit terminal-to-terminal transition and updates it directly.
	s.runsMu.Lock()
	if entry != nil && s.runs[id] == entry {
		entry.run.State = "done"
		entry.run.Review.Outcome = cloneString(&resolved)
	}
	s.runsMu.Unlock()
	return run, nil
}
func (s *Service) ListRuns(ctx context.Context, u identity.User, ws string, vaultID int64, requestedLimit *int64) ([]Run, error) {
	done, e := s.admitOperation()
	if e != nil {
		return nil, e
	}
	defer done()
	if e := s.checkRole(ctx, u, ws, auth.Viewer); e != nil {
		return nil, e
	}
	if _, e := s.vault.GetScoped(ctx, ws, vaultID); e != nil {
		return nil, e
	}
	limit := int64(50)
	if requestedLimit != nil {
		limit = *requestedLimit
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 200 {
		limit = 200
	}
	rows, e := s.repo.ListForVault(ctx, ws, vaultID, limit)
	if e != nil {
		return nil, e
	}
	runs := []Run{}
	seen := map[string]bool{}
	s.runsMu.Lock()
	for _, row := range rows {
		seen[row.ID] = true
		if live := s.runs[row.ID]; live != nil {
			runs = append(runs, cloneRun(live.run))
		} else if run, e := RowToRun(row); e == nil {
			runs = append(runs, run)
		}
	}
	for _, entry := range s.runs {
		if entry.run.VaultID == vaultID && entry.run.WorkspaceID == ws && !seen[entry.run.ID] {
			runs = append(runs, cloneRun(entry.run))
		}
	}
	s.runsMu.Unlock()
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].StartedAt == runs[j].StartedAt {
			return runs[i].ID > runs[j].ID
		}
		return runs[i].StartedAt > runs[j].StartedAt
	})
	return runs, nil
}
func (s *Service) DeleteRun(ctx context.Context, u identity.User, id string) error {
	done, e := s.admitOperation()
	if e != nil {
		return e
	}
	defer done()
	row, e := s.repo.Get(ctx, id)
	if e != nil {
		return e
	}
	if row == nil {
		return docsRunMissing(id)
	}
	if e = s.checkRole(ctx, u, row.WorkspaceID, auth.Editor); e != nil {
		return e
	}
	status := row.State
	s.runsMu.Lock()
	entry := s.runs[id]
	if entry != nil {
		status = entry.run.State
	}
	s.runsMu.Unlock()
	if entry != nil {
		entry.finalMu.Lock()
		defer entry.finalMu.Unlock()
	}
	if !IsTerminal(status) {
		return core.Error{Kind: core.Conflict, Detail: "run is still active — cancel it before deleting"}
	}
	// Join the writer before deleting so an already queued snapshot cannot
	// recreate a history row after the request reports successful deletion.
	if entry != nil {
		entry.persist.close()
	}
	if _, e = s.repo.Delete(ctx, id); e != nil {
		return e
	}
	s.runsMu.Lock()
	delete(s.runs, id)
	s.runsMu.Unlock()
	if entry != nil {
		entry.stop()
	}
	return nil
}
