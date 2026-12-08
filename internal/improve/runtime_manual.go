package improve

import (
	"context"
	"fmt"
	"os"
	"otto/internal/transcript"
	"syscall"

	"otto/internal/core"
)

// Source manual decisions authorize an existing persisted edit; they do not
// rerun today's auto-apply allowlist or invent a new workspace path restriction.
// Caller permission checks belong to the actual HTTP/control-plane adapter.
func (e *Engine) ApproveEdit(ctx context.Context, id, actor string) (Edit, error) {
	ctx, done, x := e.admit(ctx)
	if x != nil {
		return Edit{}, x
	}
	defer done()
	edit, x := e.repo.getEdit(ctx, id)
	if x != nil {
		return Edit{}, x
	}
	if EditStatus(edit.Status) != EditPending {
		return Edit{}, core.Error{Kind: core.Invalid, Detail: "edit is not pending"}
	}
	current, x := readEditTarget(edit.TargetPath)
	if x != nil {
		return Edit{}, x
	}
	if !equalSnapshot(current, edit.BeforeContent) {
		return e.decide(ctx, id, EditPending, EditConflict, actor)
	}
	applied, x := e.decide(ctx, id, EditPending, EditApplied, actor)
	if x != nil {
		return Edit{}, x
	}
	if parent := transcript.ParentPath(edit.TargetPath); parent != nil {
		_ = os.MkdirAll(*parent, 0777)
	}
	if EditKind(edit.Kind) == Remove {
		x = removeManualTarget(edit.TargetPath)
	} else {
		x = backupAndReplace(edit.TargetPath, current, edit.AfterContent)
	}
	if x != nil {
		_, _ = e.repo.setEditStatus(ctx, id, EditApplied, EditPending, nil)
		return Edit{}, x
	}
	return applied, nil
}
func (e *Engine) RejectEdit(ctx context.Context, id, actor string) (Edit, error) {
	ctx, done, x := e.admit(ctx)
	if x != nil {
		return Edit{}, x
	}
	defer done()
	edit, x := e.repo.getEdit(ctx, id)
	if x != nil {
		return Edit{}, x
	}
	if EditStatus(edit.Status) != EditPending {
		return Edit{}, core.Error{Kind: core.Invalid, Detail: "edit is not pending"}
	}
	return e.decide(ctx, id, EditPending, EditRejected, actor)
}
func (e *Engine) RollbackEdit(ctx context.Context, id, actor string) (Edit, error) {
	ctx, done, x := e.admit(ctx)
	if x != nil {
		return Edit{}, x
	}
	defer done()
	edit, x := e.repo.getEdit(ctx, id)
	if x != nil {
		return Edit{}, x
	}
	if EditStatus(edit.Status) != EditApplied {
		return Edit{}, core.Error{Kind: core.Invalid, Detail: "only applied edits can be rolled back"}
	}
	claimed, x := e.decide(ctx, id, EditApplied, EditRolledBack, actor)
	if x != nil {
		return Edit{}, x
	}
	restored, x := restoreManualRollback(edit)
	if x != nil {
		_, _ = e.repo.setEditStatus(ctx, id, EditRolledBack, EditApplied, nil)
		return Edit{}, x
	}
	if !restored {
		return e.decide(ctx, id, EditRolledBack, EditConflict, actor)
	}
	return claimed, nil
}
func restoreManualRollback(edit editRow) (bool, error) {
	current, x := readEditTarget(edit.TargetPath)
	if x != nil {
		return false, x
	}
	var expected *string
	if EditKind(edit.Kind) != Remove {
		expected = &edit.AfterContent
	}
	if !equalSnapshot(current, expected) {
		return false, nil
	}
	switch {
	case edit.BeforeContent != nil && EditKind(edit.Kind) == Remove:
		file, x := os.OpenFile(edit.TargetPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
		if os.IsExist(x) {
			return false, nil
		}
		if x != nil {
			return false, internalError(fmt.Sprintf("restore %s: %v", edit.TargetPath, x))
		}
		_, x = file.WriteString(*edit.BeforeContent)
		_ = file.Close()
		if x != nil {
			return false, internalError(fmt.Sprintf("restore %s: %v", edit.TargetPath, x))
		}
	case edit.BeforeContent != nil:
		if x = backupAndReplace(edit.TargetPath, current, *edit.BeforeContent); x != nil {
			return false, x
		}
	default:
		if x = removeManualTarget(edit.TargetPath); x != nil {
			return false, x
		}
	}
	return true, nil
}
func removeManualTarget(path string) error {
	// Rust remove_file unlinks files/symlinks and never removes a directory that
	// replaces the target after its snapshot. os.Remove also removes directories.
	if x := syscall.Unlink(path); x != nil && !os.IsNotExist(x) {
		return internalError(fmt.Sprintf("remove %s: %v", path, x))
	}
	return nil
}
