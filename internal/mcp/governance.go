package mcp

import "context"

// StageSet selects optional stages; ordering is fixed in RunGovernance.
type StageSet uint8

const (
	RegisteredServers StageSet = 1 << iota // policy-as-code, no Otto auto-approve rules
	OttoTools                              // auto-approve, no registered-server policy-as-code
)

type ApprovalGate struct{ Needed, AutoApprovable bool }
type Decision string

const (
	Approved     Decision = "approved"
	AutoApproved Decision = "auto_approved"
	Allowed      Decision = "allowed"
)

// Approval stops with the entry point's already-audited outcome unless Granted.
type Approval[Outcome any] struct {
	Granted bool
	Outcome Outcome
}

// GovernanceVerdict permits execution only after the fail-closed audit insert.
// Outcome belongs to a terminal denial/pending/dry-run; Row belongs to execution.
type GovernanceVerdict[Outcome, Row any] struct {
	Execute  bool
	Outcome  Outcome
	Row      Row
	Decision Decision
}

// GovernanceStages supplies the registered-server or Otto entry point's actual
// persistence/approval/dry-run behavior. Each terminal body audits exactly once.
type GovernanceStages[Outcome, Row any] interface {
	Policy(context.Context) (PolicyEffect, error)
	Deny(context.Context, string) (Outcome, error)
	ApprovalGate(context.Context, bool) ApprovalGate
	AutoApprove(context.Context) bool
	Approval(context.Context) (Approval[Outcome], error)
	DryRun(context.Context) (Outcome, error)
	Audit(context.Context, Decision) (Row, error)
}

// RunGovernance is the single source stage runner. A caller-requested dry run
// skips approval; a policy-required dry run alone does not. Execute means the
// supplied audit row exists, never that this function performed a tool effect.
func RunGovernance[Outcome, Row any](ctx context.Context, set StageSet, stages GovernanceStages[Outcome, Row], dryRunRequested bool) (GovernanceVerdict[Outcome, Row], error) {
	var zero GovernanceVerdict[Outcome, Row]
	terminal := func(outcome Outcome, err error) (GovernanceVerdict[Outcome, Row], error) {
		if err != nil {
			return zero, err
		}
		return GovernanceVerdict[Outcome, Row]{Outcome: outcome}, nil
	}
	policyDryRun, policyApproval := false, false
	if set&RegisteredServers != 0 {
		effect, err := stages.Policy(ctx)
		if err != nil {
			return zero, err
		}
		switch effect.Kind {
		case "deny":
			return terminal(stages.Deny(ctx, "policy denied: "+effect.Reason))
		case "require_dry_run":
			policyDryRun = true
		case "require_approval":
			policyApproval = true
		}
	}
	gate := stages.ApprovalGate(ctx, policyApproval)
	auto := set&OttoTools != 0 && gate.Needed && gate.AutoApprovable && stages.AutoApprove(ctx)
	approved := false
	if gate.Needed && !auto && !dryRunRequested {
		approval, err := stages.Approval(ctx)
		if err != nil {
			return zero, err
		}
		if !approval.Granted {
			return terminal(approval.Outcome, nil)
		}
		approved = true
	}
	if dryRunRequested || policyDryRun {
		return terminal(stages.DryRun(ctx))
	}
	decision := Allowed
	if approved {
		decision = Approved
	} else if auto {
		decision = AutoApproved
	}
	row, err := stages.Audit(ctx, decision)
	if err != nil {
		return zero, err
	}
	return GovernanceVerdict[Outcome, Row]{Execute: true, Row: row, Decision: decision}, nil
}
