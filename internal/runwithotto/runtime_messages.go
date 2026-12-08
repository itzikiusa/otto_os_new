package runwithotto

import (
	"context"
	"fmt"
	"otto/internal/channelmodel"
	"strings"
)

func stageMessage(run Run, status Status) string {
	switch status {
	case StatusResolvingSource:
		return fmt.Sprintf("Resolving %s source…", run.SourceKind)
	case StatusBuildingContext:
		return "Assembling the context packet…"
	case StatusProvisioning:
		return "Provisioning an isolated branch/worktree…"
	case StatusExecuting:
		return fmt.Sprintf("Working (%s)…", run.Mode)
	case StatusProving:
		return "Assembling the proof pack…"
	case StatusReviewing:
		return "Running AI review…"
	case StatusAwaitingApproval:
		return "Awaiting human approval."
	case StatusDraftingPR:
		return "Drafting the pull request…"
	case StatusCompleted:
		return "Done."
	}
	return string(status)
}
func approvalPrompt(run Run) string {
	proof, risk := "unknown", "?"
	if run.ProofStatus != nil {
		proof = *run.ProofStatus
	}
	if run.RiskScore != nil {
		risk = fmt.Sprint(*run.RiskScore)
	}
	branch := "otto-run/" + run.ID
	if run.Branch != nil && *run.Branch != "" {
		branch = *run.Branch
	}
	return fmt.Sprintf("🧪 *Run with Otto* — ready for review\n*%s*\nProof: %s · risk %s/100 · findings: %d (%d blocking)\n\nReply *approve* to push branch `%s` to the repo's `origin` remote and draft a PR, or *reject*.", run.Title, proof, risk, run.FindingsTotal, run.FindingsBlocking, branch)
}
func completionMessage(run Run) string {
	draft := "no PR draft was produced"
	if run.PRDraftJSON != nil {
		draft = "a PR draft is ready"
	}
	return fmt.Sprintf("✅ *Run with Otto* complete — %s for *%s*.", draft, run.Title)
}
func (r *Runtime) postOrigin(ctx context.Context, run Run, text string) {
	if run.OriginChat == nil || *run.OriginChat == "" {
		return
	}
	var channel channelmodel.Channel
	switch run.OriginKind {
	case OriginSlack:
		channel = channelmodel.Slack
	case OriginTelegram:
		channel = channelmodel.Telegram
	default:
		return
	}
	integration, err := r.integrations.Get(ctx, run.WorkspaceID, channel)
	if err != nil || integration == nil || strings.TrimSpace(*run.OriginChat) == "" {
		return
	}
	adapter := r.o.Transports.BuildAdapter(ctx, r.o.Secrets, *integration)
	if adapter != nil {
		_, _ = adapter.SendFormatted(ctx, *run.OriginChat, run.OriginThread, text)
	}
}
