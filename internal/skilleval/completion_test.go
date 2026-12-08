package skilleval

import (
	"otto/internal/skillevalcore"
	"otto/internal/skillmodel"
	"strings"
	"testing"
	"time"
)

func TestSourceCompletionOrderPreservesValidatorDimensionInImproverPrompt(t *testing.T) {
	completed := make(chan validationResult, 2)
	ready := make(chan struct{})
	go func() {
		<-ready
		completed <- validationResult{index: 0, score: 75, findings: []skillmodel.EvalFinding{{Severity: "fail", Issue: "missing permission check", Suggestion: "check ownership"}}, ok: true}
	}()
	completed <- validationResult{index: 1, score: 92, findings: []skillmodel.EvalFinding{{Severity: "warn", Issue: "quadratic scan", Suggestion: "index the rows"}}, ok: true}
	done := make(chan []skillevalcore.DimensionFinding, 1)
	go func() {
		_, findings := collectValidationResults(completed, 2, []string{"security", "performance"})
		done <- findings
	}()
	select {
	case <-done:
		close(ready)
		t.Fatal("collector returned while security task was blocked")
	case <-time.After(10 * time.Millisecond):
	}
	close(ready)
	findings := <-done
	prompt := skillevalcore.BuildImproverPrompt("task", nil, findings, "/tmp/unused")
	if !strings.Contains(prompt, "[performance] (warn) quadratic scan") {
		t.Fatal(prompt)
	}
	if !strings.Contains(prompt, "[security] (fail) missing permission check") {
		t.Fatal(prompt)
	}
	if len(findings) != 2 || findings[0].Validation != "performance" || findings[1].Validation != "security" {
		t.Fatal(findings)
	}
}
