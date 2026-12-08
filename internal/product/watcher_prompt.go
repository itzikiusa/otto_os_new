package product

import (
	"fmt"
	"strings"

	"otto/internal/core"
	"otto/internal/orchestrator"
	"otto/internal/productrepo"
	"otto/internal/serdejson"
)

type reconcileAnswer struct {
	QuestionID string `json:"question_id"`
	Answer     string `json:"answer"`
}
type reconcileQuestion struct {
	Text      string `json:"text"`
	Rationale string `json:"rationale"`
	Category  string `json:"category"`
}
type reconcileResult struct {
	Answered            []reconcileAnswer   `json:"answered"`
	NewQuestions        []reconcileQuestion `json:"new_questions"`
	RecommendedNextStep string              `json:"recommended_next_step"`
}

var reconcileAnswerSchema = serdejson.Schema{Name: "ReconcileAnswer", Fields: []serdejson.Field{stringField("question_id", false), stringField("answer", false)}}
var reconcileQuestionSchema = serdejson.Schema{Name: "ReconcileQuestion", Fields: []serdejson.Field{stringField("text", false), stringField("rationale", false), stringField("category", false)}}
var reconcileSchema = serdejson.Schema{Name: "ReconcileResult", Fields: []serdejson.Field{structsField("answered", &reconcileAnswerSchema, false), structsField("new_questions", &reconcileQuestionSchema, false), stringField("recommended_next_step", false)}}

func parseReconcile(raw string) (reconcileResult, error) {
	value, ok := extractFindingsAs[reconcileResult](raw, reconcileSchema)
	invalid := func() (reconcileResult, error) {
		return reconcileResult{}, core.Error{Kind: core.Upstream, Detail: "invalid reconciliation result; comments remain pending"}
	}
	if !ok {
		return invalid()
	}
	for _, a := range value.Answered {
		if strings.TrimSpace(a.QuestionID) == "" || strings.TrimSpace(a.Answer) == "" {
			return invalid()
		}
	}
	for _, q := range value.NewQuestions {
		if strings.TrimSpace(q.Text) == "" {
			return invalid()
		}
	}
	return value, nil
}

const reconcileContract = "Respond with EXACTLY ONE ```json block:\n{\"answered\":[{\"question_id\":\"...\",\"answer\":\"...\"}],\"new_questions\":[{\"text\":\"...\",\"rationale\":\"...\",\"category\":\"...\"}],\"recommended_next_step\":\"...\",\"rationale\":\"...\"}"

// BuildReconcilePrompt quotes comments through the shared third-party-data
// fence. The source caller appends reconcileContract separately.
func BuildReconcilePrompt(questions []productrepo.ProductQuestion, comments string) (string, error) {
	var p strings.Builder
	p.WriteString("You are an assistant reconciling new comments on a product story with open clarifying questions. Review the comments and determine which questions (if any) have been answered. Also identify any new questions raised by the comments. Recommend the next step for the product owner.\n\n")
	p.WriteString("## Open Questions\n\n")
	if len(questions) == 0 {
		p.WriteString("(none)\n\n")
	} else {
		for _, q := range questions {
			fmt.Fprintf(&p, "- **ID:** %s\n  **Question:** %s\n\n", q.ID, q.Text)
		}
	}
	p.WriteString("## New Comments\n\n")
	if strings.TrimSpace(comments) == "" {
		p.WriteString("(none)\n\n")
	} else {
		fenced, e := orchestrator.FenceUntrusted("the new issue comments", comments)
		if e != nil {
			return "", e
		}
		p.WriteString(fenced)
		p.WriteString("\n\n")
	}
	return p.String(), nil
}
