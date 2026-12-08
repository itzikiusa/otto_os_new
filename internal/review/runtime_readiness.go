package review

import (
	"context"
	"otto/internal/auth"
	"otto/internal/findingmodel"
)

type ReadinessReview struct {
	ReviewID               string `json:"review_id"`
	UnresolvedTotal        uint64 `json:"unresolved_total"`
	UnresolvedBlockerCount uint64 `json:"unresolved_blocker_count"`
	TotalFindings          uint64 `json:"total_findings"`
}
type PRReadiness struct {
	CIStatus        string           `json:"ci_status"`
	Approvals       uint64           `json:"approvals"`
	Mergeable       *bool            `json:"mergeable"`
	Conflicts       bool             `json:"conflicts"`
	Review          *ReadinessReview `json:"review"`
	Unpushed        *uint64          `json:"unpushed"`
	BranchFreshness string           `json:"branch_freshness"`
}

func (r *Runtime) localBranchFacts(ctx context.Context, repo, source, target string) (*uint64, string) {
	return r.gitHost.LocalBranchFacts(ctx, repo, source, target)
}

// ComputeReadiness is source best-effort for live forge/local facts, while a
// failed actual findings read fails the request. Its workflow status axis is
// deliberately distinct from the legacy review detection-state counts.
func (r *Runtime) ComputeReadiness(ctx context.Context, caller auth.Context, repo RepoRef, pr uint64, review *Review, services PRServices) (PRReadiness, error) {
	if e := r.admit(); e != nil {
		return PRReadiness{}, e
	}
	defer r.tasks.Done()
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	defer cancel()
	out := PRReadiness{CIStatus: "none", BranchFreshness: "unknown"}
	if review != nil {
		findings, e := r.o.Findings.ListFullForReview(owned, review.ID)
		if e != nil {
			return out, e
		}
		block := ReadinessReview{ReviewID: review.ID, TotalFindings: uint64(len(findings))}
		for _, f := range findings {
			if f.Status == findingmodel.StatusOpen || f.Status == findingmodel.StatusAccepted || f.Status == findingmodel.StatusFixed {
				block.UnresolvedTotal++
				if f.Severity == findingmodel.SeverityCritical || f.Severity == findingmodel.SeverityHigh {
					block.UnresolvedBlockerCount++
				}
			}
		}
		out.Review = &block
	}
	facts, e := r.gitHost.FetchPRReadiness(owned, caller, repo, pr, services)
	if e != nil {
		return out, nil
	}
	if facts.CIStatus != nil {
		out.CIStatus = *facts.CIStatus
	}
	out.Approvals = facts.Approvals
	out.Mergeable = facts.Mergeable
	out.Unpushed, out.BranchFreshness = r.localBranchFacts(owned, repo.Path, facts.SourceBranch, facts.TargetBranch)
	return out, nil
}
