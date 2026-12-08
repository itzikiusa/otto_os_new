package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/expr"
	"otto/internal/orderedjson"
	"otto/internal/textutil"
	"slices"
	"strings"
)

type exprCheckCriterion struct {
	id, text, rule string
}

func parseExprCheck(params json.RawMessage) ([]exprCheckCriterion, error) {
	fields := bindingFields(params)
	if raw := fields["final_review"]; len(raw) != 0 && string(raw) != "null" {
		var enabled bool
		if json.Unmarshal(raw, &enabled) != nil || enabled {
			return nil, invalid("check: completion review is unsupported")
		}
	}
	var saved []json.RawMessage
	if json.Unmarshal(fields["criteria"], &saved) != nil || len(saved) == 0 {
		return nil, invalid("check: add at least one criterion")
	}
	out := make([]exprCheckCriterion, 0, len(saved))
	seen := make(map[string]bool, len(saved))
	for _, raw := range saved {
		item := bindingFields(raw)
		mode, _ := stringSpec(item, "verify")
		if mode != "expr" {
			return nil, invalid("check: only expr criteria are supported")
		}
		id, _ := stringSpec(item, "id")
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || trimmed == "." || strings.Contains(trimmed, "..") ||
			strings.ContainsAny(trimmed, "/\\\x00") || seen[trimmed] {
			return nil, invalid("check: criterion ids must be unique plain names")
		}
		seen[trimmed] = true
		text, _ := stringSpec(item, "text")
		rule, _ := stringSpec(item, "expr")
		rule = strings.TrimSpace(rule)
		if strings.TrimSpace(text) == "" || rule == "" {
			return nil, invalid("check: each criterion needs text and a rule")
		}
		if err := expr.Validate(rule); err != nil {
			return nil, invalid("check: invalid rule: " + err.Error())
		}
		out = append(out, exprCheckCriterion{id, text, rule})
	}
	return out, nil
}

func exprCheckLoopOptions(params map[string]json.RawMessage) error {
	for _, key := range []string{"hold_when_unmet", "stop_on_repeat_failure"} {
		var enabled bool
		if json.Unmarshal(params[key], &enabled) == nil && enabled {
			return invalid("check: " + key + " is unsupported")
		}
	}
	if raw := params["max_active_s"]; len(raw) > 0 && string(raw) != "null" {
		return invalid("check: max_active_s is unsupported")
	}
	return nil
}

type exprCheckProgress struct {
	Value  *float64       `json:"value,omitempty"`
	Target *float64       `json:"target,omitempty"`
	Label  *string        `json:"label,omitempty"`
	Values map[string]any `json:"values"`
}

type exprCheckRow struct {
	ID         string             `json:"id"`
	Text       string             `json:"text"`
	Verify     string             `json:"verify"`
	Met        bool               `json:"met"`
	Evidence   string             `json:"evidence"`
	VerifiedBy string             `json:"verified_by"`
	Progress   *exprCheckProgress `json:"progress,omitempty"`
}

type exprCheckOutput struct {
	Criteria         []exprCheckRow `json:"criteria"`
	AllMet           bool           `json:"all_met"`
	Met              int            `json:"met"`
	Total            int            `json:"total"`
	ProgressPct      int            `json:"progress_pct"`
	Verdict          string         `json:"verdict"`
	Feedback         string         `json:"feedback"`
	FeedbackMD       string         `json:"feedback_md"`
	RepeatSignature  string         `json:"repeat_signature"`
	RepeatedFailures uint32         `json:"repeated_failures"`
	Summary          string         `json:"summary"`
}

var exprCheckMDCell = strings.NewReplacer("|", "\\|", "\n", " ")

// Only the deterministic rule result owns this table. The ordinary step
// persister keeps the raw output separate and supplies the single MD write.
func renderExprCheckStepMD(raw json.RawMessage) (string, bool) {
	var result exprCheckOutput
	if json.Unmarshal(raw, &result) != nil || len(result.Criteria) == 0 ||
		result.Total != len(result.Criteria) || (result.Verdict != "continue" && result.Verdict != "achieved") {
		return "", false
	}
	var md strings.Builder
	fmt.Fprintf(&md, "**%d of %d criteria met** · verdict %s\n\n", result.Met, result.Total, result.Verdict)
	md.WriteString("| Criterion | Check | Result | Evidence |\n|---|---|---|---|\n")
	for _, criterion := range result.Criteria {
		if criterion.Verify != "expr" || criterion.VerifiedBy != "rule" {
			return "", false
		}
		status := "Not met"
		if criterion.Met {
			status = "Met"
		}
		headline, _, _ := strings.Cut(criterion.Evidence, "\n--- verify output ---\n")
		fmt.Fprintf(&md, "| %s | rule | %s | %s |\n",
			exprCheckMDCell.Replace(criterion.Text), status, exprCheckMDCell.Replace(headline))
	}
	if feedback := strings.TrimSpace(result.Feedback); feedback != "" {
		fmt.Fprintf(&md, "\n%s\n", feedback)
	}
	const truncated = "\n… [truncated by otto: handoff exceeded 5 MiB]"
	if md.Len() > OutputJSONCap {
		return textutil.ClipBytesOnCharBoundary(md.String(), OutputJSONCap-len(truncated)) + truncated, true
	}
	return md.String(), true
}

func evaluateExprCheckRule(rule string, context json.RawMessage) (bool, string, *exprCheckProgress) {
	result := expr.InspectBool(rule, context)
	evidence := fmt.Sprintf("%s is %t", rule, result.Met)
	if len(result.Paths) == 0 {
		return result.Met, evidence, nil
	}
	progress := &exprCheckProgress{Values: make(map[string]any, len(result.Paths))}
	for _, path := range result.Paths {
		progress.Values[path.Name] = compactExprValue(path.Value, 120)
	}
	if cmp := result.Comparison; cmp != nil && cmp.Floor {
		progress.Value, progress.Target = &cmp.Value, &cmp.Target
	}
	if !result.Met {
		var label string
		if cmp := result.Comparison; cmp != nil {
			label = fmt.Sprintf("%s = %s (target %s)", result.Paths[0].Name,
				formatExprNumber(cmp.Value), formatExprNumber(cmp.Target))
		} else {
			parts := make([]string, 0, 2)
			for _, path := range result.Paths[:min(len(result.Paths), 2)] {
				v := compactExprValue(path.Value, 60)
				if v == nil {
					v = "null"
				}
				parts = append(parts, fmt.Sprintf("%s = %v", path.Name, v))
			}
			label = strings.Join(parts, ", ")
		}
		progress.Label = &label
	}
	return result.Met, evidence, progress
}

func compactExprValue(value any, width int) any {
	switch v := value.(type) {
	case nil, bool, json.Number, int64, uint64, float64:
		return v
	case string:
		return textutil.ClipChars(v, width)
	default:
		return textutil.ClipChars(string(encodeRaw(v)), width)
	}
}

func formatExprNumber(v float64) string {
	if math.Abs(v-math.Round(v)) < 1e-9 {
		return fmt.Sprintf("%.0f", math.Round(v))
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", v), "0"), ".")
}

func (s *Service) executeExprCheck(ctx context.Context, runID string, node Node, input json.RawMessage, loopID string, iteration, index uint64) (json.RawMessage, []string, error) {
	criteria, err := parseExprCheck(node.Params)
	if err != nil {
		return nil, nil, err
	}
	runInput := s.cachedRunInput(runID)
	steps := bindingFields(input)["_steps"]
	if iteration == 0 || loopID == "" || len(runInput) == 0 || len(steps) == 0 {
		return nil, nil, invalid("check: missing nested driver context")
	}
	evalContext := orderedjson.New()
	evalContext.Set("iteration", iteration)
	evalContext.Set("steps", steps)
	evalContext.Set("last", input)
	evalContext.Set("input", runInput)
	rawContext := encodeRaw(evalContext)
	result := exprCheckOutput{Total: len(criteria), Verdict: "continue", Criteria: make([]exprCheckRow, 0, len(criteria))}
	var feedback strings.Builder
	type failureSignature struct {
		id, evidence string
		label        *string
	}
	var unmet []failureSignature
	for _, criterion := range criteria {
		met, evidence, progress := evaluateExprCheckRule(criterion.rule, rawContext)
		result.Criteria = append(result.Criteria, exprCheckRow{
			ID: criterion.id, Text: criterion.text, Verify: "expr", Met: met, Evidence: evidence,
			VerifiedBy: "rule", Progress: progress,
		})
		if met {
			result.Met++
			continue
		}
		fmt.Fprintf(&feedback, "- Not met: %s — %s\n", criterion.text, evidence)
		var label *string
		if progress != nil {
			label = progress.Label
		}
		unmet = append(unmet, failureSignature{criterion.id, strings.TrimSpace(evidence), label})
	}
	result.ProgressPct = result.Met * 100 / result.Total
	result.AllMet = result.Met == result.Total
	result.Summary = fmt.Sprintf("%d of %d criteria met", result.Met, result.Total)
	if result.AllMet {
		result.Verdict = "achieved"
	} else {
		result.FeedbackMD = textutil.ClipBytesOnCharBoundary(feedback.String(), 3*1024)
		slices.SortFunc(unmet, func(a, b failureSignature) int { return strings.Compare(a.id, b.id) })
		signature := make([][3]any, 0, len(unmet))
		for _, failure := range unmet {
			signature = append(signature, [3]any{failure.id, failure.evidence, failure.label})
		}
		result.RepeatSignature = string(encodeRaw(signature))
		result.RepeatedFailures = 1
		if iteration > 1 {
			previousID := fmt.Sprintf("%s#%d.%d", loopID, iteration-1, index)
			if cp, err := s.o.Store.Checkpoint(ctx, runID, previousID); err == nil && cp != nil && cp.Kind == "check" && cp.Status == NodeSuccess {
				var previous exprCheckOutput
				if json.Unmarshal(cp.Output, &previous) == nil && previous.RepeatSignature == result.RepeatSignature {
					result.RepeatedFailures += previous.RepeatedFailures
				}
			}
		}
	}
	raw, err := orderedjson.Marshal(result)
	return raw, []string{result.Summary}, err
}
