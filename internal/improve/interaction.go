package improve

import (
	"context"
	"fmt"
	"strings"
)

// EvolveInteraction implements the source channel hook using this actual engine.
// Unlike explicit/manual evolve, the channel boundary requires workspace enabled
// and stays silent on failure, empty evidence or runs with no changed edits.
func (e *Engine) EvolveInteraction(ctx context.Context, sessionID string) *string {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return nil
	}
	defer done()
	session, err := e.sessions.Get(ctx, sessionID)
	if err != nil {
		return nil
	}
	workspace, err := e.workspaces.Get(ctx, session.WorkspaceID)
	if err != nil || !cfgForWorkspace(workspace).Enabled {
		return nil
	}
	id, err := e.EvolveSession(ctx, sessionID)
	if err != nil {
		return nil
	}
	rows, err := e.repo.listEdits(ctx, id)
	if err != nil {
		return nil
	}
	edits := make([]Edit, len(rows))
	for i, row := range rows {
		edits[i] = publicEdit(row)
	}
	return SummarizeInteractionEdits(edits)
}

// Target labels intentionally follow the source filename suffix, not the target
// enum; duplicate applied labels collapse in first-seen order, pending rows count.
func SummarizeInteractionEdits(edits []Edit) *string {
	applied := []string{}
	pending := 0
	for _, edit := range edits {
		if edit.Status == EditPending {
			pending++
		}
		if edit.Status != EditApplied {
			continue
		}
		kind := "skill"
		if strings.HasSuffix(edit.TargetRef, ".md") {
			kind = "memory"
		}
		label := kind + " `" + edit.TargetRef + "`"
		seen := false
		for _, prior := range applied {
			if prior == label {
				seen = true
				break
			}
		}
		if !seen {
			applied = append(applied, label)
		}
	}
	if len(applied) == 0 && pending == 0 {
		return nil
	}
	message := "🛠️ Self-improvement: "
	if len(applied) == 0 {
		plural := "s"
		if pending == 1 {
			plural = ""
		}
		message += fmt.Sprintf("%d change%s proposed, awaiting approval", pending, plural)
	} else {
		message += "updated " + strings.Join(applied, ", ")
		if pending > 0 {
			message += fmt.Sprintf(" · %d more awaiting approval", pending)
		}
	}
	return &message
}
