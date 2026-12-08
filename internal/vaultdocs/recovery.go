package vaultdocs

import (
	"context"
	"errors"
	"os"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/transcript"
	"otto/internal/vault"
	"strings"
)

// MarkRunInterrupted preserves completed stages and prior errors. Reviewers on the
// configuration template intentionally retain their states, as in the source.
func MarkRunInterrupted(run *Run) bool {
	if IsTerminal(run.State) {
		return false
	}
	run.State = "interrupted"
	if run.Error == nil {
		v := "interrupted by a daemon restart"
		run.Error = &v
	}
	now := chronotime.Now().RFC3339()
	run.FinishedAt = &now
	moving := func(s string) bool { return s == "pending" || s == "running" }
	for i := range run.Agents {
		if moving(run.Agents[i].State) {
			run.Agents[i].State = "interrupted"
		}
	}
	if moving(run.Summarizer.State) {
		run.Summarizer.State = "interrupted"
	}
	if run.Review.State == "pending" || run.Review.State == "reviewing" || run.Review.State == "revising" {
		run.Review.State = "interrupted"
	}
	for i := range run.Review.Rounds {
		r := &run.Review.Rounds[i]
		if r.State == "reviewing" || r.State == "revising" {
			r.State = "interrupted"
		}
		for j := range r.Reviewers {
			if moving(r.Reviewers[j].State) {
				r.Reviewers[j].State = "interrupted"
			}
		}
		if moving(r.Revision.State) {
			r.Revision.State = "interrupted"
		}
	}
	return true
}

// PersistInterruptedRow changes both the list column and nested snapshot in one
// write. Malformed historical snapshots stay byte-for-byte available for diagnosis.
func (r *Repository) PersistInterruptedRow(ctx context.Context, row *RunRow) (*Run, error) {
	row.State = "interrupted"
	var run Run
	var result *Run
	if e := run.UnmarshalJSON([]byte(row.Payload)); e == nil {
		MarkRunInterrupted(&run)
		if payload, e := orderedjson.Marshal(run); e == nil {
			row.Payload = string(payload)
		}
		row.FinishedAt = run.FinishedAt
		result = &run
	}
	if e := r.Upsert(ctx, *row); e != nil {
		return nil, e
	}
	return result, nil
}

// TrashOrphanDrafts moves only a run-owned draft directory. Atomic no-replace
// protects an existing trash entry even when a competing process creates it.
func TrashOrphanDrafts(root, runID string) bool {
	return trashOrphanDrafts(root, runID, true)
}

func legacyDraftKey(runID string) string {
	chars := []rune(runID)
	if len(chars) > 8 {
		chars = chars[:8]
	}
	return string(chars)
}

func trashOrphanDrafts(root, runID string, allowLegacy bool) bool {
	// Run IDs are generated as ULIDs. Never reinterpret corrupt historical
	// payload IDs as filesystem paths during cleanup.
	if runID == "" || runID == "." || runID == ".." || strings.ContainsAny(runID, "/\\\x00") {
		return false
	}
	name := "docs-run-" + runID
	src := transcript.JoinPath(root, "_drafts", name)
	info, e := os.Lstat(src)
	if os.IsNotExist(e) && allowLegacy {
		name = "docs-run-" + legacyDraftKey(runID)
		src = transcript.JoinPath(root, "_drafts", name)
		info, e = os.Lstat(src)
	}
	if e != nil || !info.IsDir() {
		return false
	}
	trash := transcript.JoinPath(root, ".trash")
	if e := os.MkdirAll(trash, 0755); e != nil {
		return false
	}
	dst := transcript.JoinPath(trash, name)
	if _, e := os.Stat(dst); e == nil {
		dst = transcript.JoinPath(trash, name+"-interrupted")
	}
	return moveDraftsNoReplace(src, dst) == nil
}

// RecoverInterrupted is awaited before admission. KickScan uses the actual Vault
// engine's owned task lifecycle, keeping full-vault scans off boot's critical path.
func (r *Repository) RecoverInterrupted(ctx context.Context, engine *vault.Engine) error {
	if engine == nil || engine.Store().Pool() != r.store {
		return recoveryDependencyError()
	}
	rows, e := r.ListUnfinished(ctx)
	if e != nil {
		return e
	}
	rescan := map[int64]bool{}
	for i := range rows {
		row := &rows[i]
		run, e := r.PersistInterruptedRow(ctx, row)
		if e != nil {
			return e
		}
		if run != nil && run.Kind == "docs" && len(run.Agents) > 1 {
			if run.ID != row.ID {
				continue
			}
			v, e := engine.GetScoped(ctx, row.WorkspaceID, row.VaultID)
			// Terminal peers can still have drafts after an error, so consider all
			// durable docs rows rather than only this restart's unfinished rows.
			var owners int
			prefix := legacyDraftKey(run.ID)
			if err := r.store.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM vault_docs_runs WHERE ws_id=? AND vault_id=? AND kind='docs' AND substr(id,1,?)=?`, row.WorkspaceID, row.VaultID, len([]rune(prefix)), prefix).Scan(&owners); err != nil {
				return dbError("classify legacy draft ownership", err)
			}
			allowLegacy := owners == 1
			if e == nil && trashOrphanDrafts(v.RootPath, run.ID, allowLegacy) {
				rescan[row.VaultID] = true
			}
		}
	}
	for id := range rescan {
		engine.KickScan(id)
	}
	return nil
}

func recoveryDependencyError() error {
	return errors.New("vault docs recovery requires the same actual state store and Vault engine")
}
