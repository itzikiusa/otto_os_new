package runwithotto

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"otto/internal/netguard"
	"otto/internal/orderedjson"
)

func optionalString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

// BuildCallbackPayload carries only the source public result shape. Callback
// destination, source body, prompt, account references and secrets are absent.
func BuildCallbackPayload(run Run) *orderedjson.Object {
	var risk any
	if run.RiskScore != nil {
		risk = *run.RiskScore
	}
	return sourceMeta("run_id", run.ID, "workspace_id", run.WorkspaceID, "status", string(run.Status), "awaiting_approval", run.Status == StatusAwaitingApproval, "terminal", run.Status.Terminal(), "title", run.Title, "source_kind", string(run.SourceKind), "source_ref", run.SourceRef, "source_url", optionalString(run.SourceURL), "mode", string(run.Mode), "proof_status", optionalString(run.ProofStatus), "risk_score", risk, "findings_total", run.FindingsTotal, "findings_blocking", run.FindingsBlocking, "has_pr_draft", run.PRDraftJSON != nil, "pr_url", optionalString(run.PRURL), "approval_decision", optionalString(run.ApprovalDecision), "error", optionalString(run.Error))
}

// DeliverCallback is source best effort and admitted on the existing owner.
// A nil guard uses the secure default; trusted host options may provide the
// shared resolver/proxy policy. A Job or request cannot select this authority.
func (s *Service) DeliverCallback(ctx context.Context, run Run, guard *netguard.Guard) {
	ctx, done, err := s.admit(ctx)
	if err != nil {
		return
	}
	defer done()
	if run.CallbackURL == nil {
		return
	}
	target := strings.TrimSpace(*run.CallbackURL)
	if target == "" {
		return
	}
	record := func(message string) {
		stage := string(run.Status)
		_, _ = s.repo.AddEvent(ctx, NewEvent{RunID: run.ID, WorkspaceID: run.WorkspaceID, Kind: "delivery", Status: &stage, Message: message})
	}
	if guard == nil {
		guard = &netguard.Guard{}
	}
	if err = guard.CheckURL(ctx, target); err != nil {
		record("Callback blocked (SSRF guard): " + err.Error())
		return
	}
	raw, err := orderedjson.Marshal(BuildCallbackPayload(run))
	if err != nil {
		record("Callback failed: " + err.Error())
		return
	}
	client := guard.NewClient()
	client.Timeout = 20 * time.Second
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(raw))
	if err != nil {
		record("Callback failed: " + err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := client.Do(req)
	if err != nil {
		record("Callback failed: " + err.Error())
		return
	}
	defer response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		record(fmt.Sprintf("Callback delivered (%s)", response.Status))
	} else {
		record("Callback returned " + response.Status)
	}
}
