package runtime

import (
	"context"
	"otto/internal/swarmrepo"
	"strings"
)

type verificationTreeKind uint8

const (
	verificationMerge verificationTreeKind = iota
	verificationNoMerge
	verificationHold
)

type verificationTree struct {
	Kind                     verificationTreeKind
	CWD, Branch, Integration string
}

func verificationLookupUnreadable(err error) bool { return err != nil }
func chooseVerificationTree(stored *string, expected, branch, integration string, resolved CWDInfo) verificationTree {
	var cwd *string
	if stored != nil {
		v := strings.TrimSpace(*stored)
		if v != "" {
			cwd = &v
		}
	}
	if cwd != nil && *cwd == expected {
		return verificationTree{verificationMerge, expected, branch, integration}
	}
	if cwd != nil && *cwd != resolved.Path {
		return verificationTree{Kind: verificationHold}
	}
	if resolved.Branch != nil && resolved.IntegrationBranch != nil {
		return verificationTree{verificationMerge, resolved.Path, *resolved.Branch, *resolved.IntegrationBranch}
	}
	return verificationTree{Kind: verificationNoMerge}
}

// A failed run projection is never missing provenance. The caller must hold
// verification on error; only a successful nil read permits legacy completion.
func (h *Host) recordedTaskCWD(ctx context.Context, task swarmrepo.SwarmTask, agent string) (*string, error) {
	status := "done"
	runs, e := h.options.Repository.ListRuns(ctx, swarmrepo.RunFilter{SwarmID: &task.SwarmID, AgentID: &agent, Status: &status})
	if e != nil {
		return nil, e
	}
	var selected *swarmrepo.SwarmRun
	for _, run := range runs {
		if run.TaskID == nil || *run.TaskID != task.ID || (run.Kind != "task" && run.Kind != "planning") {
			continue
		}
		if selected == nil || run.EnqueuedAt.Compare(selected.EnqueuedAt) >= 0 {
			copy := run
			selected = &copy
		}
	}
	if selected == nil || selected.Result == nil {
		return nil, nil
	}
	return selectedString(*selected.Result, "cwd"), nil
}
