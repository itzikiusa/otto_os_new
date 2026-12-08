package vaultdocs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/textutil"
)

const MaxUserRetries uint32 = 5
const MaxAutoRetries uint32 = 1
const DraftInlineCap = 60000
const RefineInlineCap = 30000

var vaultReviewerSkills = [...]string{"vault-docs-review", "vault-api-review", "vault-data-review", "vault-runtime-review", "vault-evidence-review"}
var vaultReviewCategories = [...]string{"coverage", "api", "data", "runtime", "evidence", "quality"}

func ReviewerSkills() []string   { return append([]string(nil), vaultReviewerSkills[:]...) }
func ReviewCategories() []string { return append([]string(nil), vaultReviewCategories[:]...) }

type ReviewAction string

const (
	ReviewPending   ReviewAction = "pending"
	ReviewClean     ReviewAction = "clean"
	ReviewRevise    ReviewAction = "revise"
	ReviewExhausted ReviewAction = "exhausted"
	ReviewError     ReviewAction = "error"
)

type Draft struct{ Path, Content string }

func ValidateReviewRequest(review ReviewRequest) error {
	if len(review.Reviewers) == 0 || len(review.Reviewers) > 4 {
		return errors.New("review.reviewers must be 1..=4 when review is enabled")
	}
	if review.MaxIterations < 1 || review.MaxIterations > 10 {
		return errors.New("review.max_iterations must be 1..=10")
	}
	for index, reviewer := range review.Reviewers {
		if !promptContains(vaultReviewerSkills[:], strings.TrimSpace(reviewer.Skill)) {
			return fmt.Errorf("review.reviewers[%d] has unknown reviewer skill '%s'; expected one of: %s", index, reviewer.Skill, strings.Join(vaultReviewerSkills[:], ", "))
		}
	}
	return nil
}
func promptContains(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}
func ParseReviewFindings(content string) ([]Finding, error) {
	findings, err := DecodeFindings([]byte(strings.TrimSpace(content)))
	if err != nil {
		return nil, fmt.Errorf("review output must be a valid JSON finding array: %s", err)
	}
	for index, f := range findings {
		if !promptContains([]string{"blocking", "major", "minor"}, f.Severity) {
			return nil, fmt.Errorf("review finding %d severity must be blocking, major, or minor", index)
		}
		if !promptContains(vaultReviewCategories[:], f.Category) {
			return nil, fmt.Errorf("review finding %d category must be one of: %s", index, strings.Join(vaultReviewCategories[:], ", "))
		}
		for _, x := range []struct{ name, value string }{{"summary", f.Summary}, {"missed_item", f.MissedItem}, {"required_fix", f.RequiredFix}} {
			if strings.TrimSpace(x.value) == "" {
				return nil, fmt.Errorf("review finding %d requires non-empty %s", index, x.name)
			}
		}
		if len(f.Evidence) == 0 {
			return nil, fmt.Errorf("review finding %d requires at least one evidence location", index)
		}
		for evidenceIndex, e := range f.Evidence {
			repo := e.RepoPath != nil && strings.TrimSpace(*e.RepoPath) != "" && e.Line != nil && *e.Line > 0
			doc := e.DocPath != nil && strings.TrimSpace(*e.DocPath) != "" && e.Section != nil && strings.TrimSpace(*e.Section) != ""
			if !repo && !doc {
				return nil, fmt.Errorf("review finding %d evidence %d requires repo_path+line or doc_path+section", index, evidenceIndex)
			}
		}
	}
	return findings, nil
}
func AllReviewersClean(reviewers []Reviewer) bool {
	if len(reviewers) == 0 {
		return false
	}
	for _, r := range reviewers {
		if r.State != "done" || len(r.Findings) != 0 {
			return false
		}
	}
	return true
}
func FreshReviewRound(iteration uint8, configured []Reviewer) ReviewRound {
	out := ReviewRound{Iteration: iteration, State: "reviewing", Reviewers: []Reviewer{}, Revision: Revision{State: "skipped", ChangedPaths: []string{}}}
	for _, r := range configured {
		out.Reviewers = append(out.Reviewers, Reviewer{Index: r.Index, Provider: r.Provider, Model: clonePromptString(r.Model), Skill: r.Skill, Focus: clonePromptString(r.Focus), State: "pending", Findings: []Finding{}})
	}
	return out
}
func clonePromptString(v *string) *string {
	if v == nil {
		return nil
	}
	s := *v
	return &s
}
func NextReviewAction(reviewers []Reviewer, currentIteration, maxIterations uint8) ReviewAction {
	if len(reviewers) == 0 {
		return ReviewError
	}
	for _, r := range reviewers {
		if r.State != "pending" && r.State != "running" && r.State != "done" {
			return ReviewError
		}
	}
	for _, r := range reviewers {
		if r.State == "pending" || r.State == "running" {
			return ReviewPending
		}
	}
	if AllReviewersClean(reviewers) {
		return ReviewClean
	}
	if currentIteration >= maxIterations {
		return ReviewExhausted
	}
	return ReviewRevise
}
func ReviewRoundOutcomeFor(reviewers []Reviewer, iteration, maxIterations uint8) ReviewAction {
	v := NextReviewAction(reviewers, iteration, maxIterations)
	if v == ReviewPending {
		return ReviewError
	}
	return v
}
func ValidDoneMarker(text string) bool {
	value, e := orderedjson.Decode([]byte(text))
	if e != nil {
		return false
	}
	status, _ := promptObjectGet(value, "status")
	summary, _ := promptObjectGet(value, "summary")
	s, ok := summary.(string)
	return status == "done" && ok && strings.TrimSpace(s) != ""
}
func DoneMarkerPrompt(path string) string {
	return sourcePrompt(DoneMarker1, map[string]string{"": path})
}
func RequireAuthorResults(path string) error {
	raw, e := os.ReadFile(path)
	if e == nil {
		v, err := orderedjson.Decode(raw)
		if err == nil {
			a, ok := v.([]any)
			if !ok {
				vv, _ := promptObjectGet(v, "written")
				a, ok = vv.([]any)
			}
			if ok {
				valid := true
				for _, item := range a {
					if _, isString := item.(string); !isString {
						valid = false
						break
					}
				}
				if valid {
					return nil
				}
			}
		}
	}
	return core.Error{Kind: core.Invalid, Detail: "author did not write valid {\"written\": [...]} results"}
}
func DraftDir(run8 string, n int) string { return fmt.Sprintf("_drafts/docs-run-%s/agent-%d", run8, n) }
func NormalizeTargetDir(raw string) (string, error) {
	target := strings.Trim(strings.TrimSpace(raw), "/")
	if target == "" {
		return "", nil
	}
	bad := strings.Contains(target, "\\")
	for _, segment := range strings.Split(target, "/") {
		if segment == "" || strings.HasPrefix(segment, ".") {
			bad = true
			break
		}
	}
	if bad {
		return "", core.Error{Kind: core.Invalid, Detail: "invalid target_dir: " + raw}
	}
	return target, nil
}
func DirDisplay(targetDir string) string {
	if targetDir == "" {
		return "the vault root (no folder prefix)"
	}
	return "`" + targetDir + "/`"
}
func CapChars(s string, cap int) (string, bool) {
	if cap < 0 {
		cap = 0
	}
	count := 0
	for i := range s {
		if count == cap {
			return s[:i], true
		}
		count++
	}
	return s, false
}
func OKFBlock(okf bool, inline *string) string {
	var b strings.Builder
	if okf {
		b.WriteString(OkfBlock0)
	}
	if inline != nil {
		b.WriteString(OkfBlock1)
		b.WriteString(*inline)
		b.WriteString(OkfBlock2)
	} else if okf {
		b.WriteString(OkfBlock3)
	}
	return b.String()
}
func BuildWriterPrompt(userPrompt string, vaultID int64, n, m int, run8, targetDir string, okf bool, inline, resultsPath *string) string {
	args := map[string]string{"n": strconv.Itoa(n), "m": strconv.Itoa(m), "vault_id": strconv.FormatInt(vaultID, 10), "dd": DirDisplay(targetDir), "user_prompt": userPrompt, "dir": DraftDir(run8, n)}
	var p strings.Builder
	p.WriteString(BuildWriterPrompt0)
	if m > 1 {
		p.WriteString(sourcePrompt(BuildWriterPrompt1, args))
	} else {
		p.WriteString(sourcePrompt(BuildWriterPrompt2, args))
		if okf {
			p.WriteString(sourcePrompt(BuildWriterPrompt3, args))
		}
	}
	p.WriteString(BuildWriterPrompt4)
	p.WriteString(DocsStepRules)
	p.WriteString(OKFBlock(okf, inline))
	if resultsPath != nil {
		args["rp"] = *resultsPath
		p.WriteString(sourcePrompt(BuildWriterPrompt5, args))
	}
	p.WriteString(BuildWriterPrompt6)
	p.WriteString(sourcePrompt(BuildWriterPrompt7, args))
	return p.String()
}
func BuildSummarizerPrompt(userPrompt string, vaultID int64, m int, targetDir string, drafts []Draft, okf bool, inline *string, resultsPath string) string {
	args := map[string]string{"m": strconv.Itoa(m), "vault_id": strconv.FormatInt(vaultID, 10), "dd": DirDisplay(targetDir), "DRAFT_INLINE_CAP": strconv.Itoa(DraftInlineCap), "results_path": resultsPath, "user_prompt": userPrompt}
	var p strings.Builder
	p.WriteString(sourcePrompt(BuildSummarizerPrompt0, args))
	if okf {
		p.WriteString(sourcePrompt(BuildSummarizerPrompt1, args))
	}
	p.WriteString(DocsStepRules)
	p.WriteString(OKFBlock(okf, inline))
	p.WriteString(sourcePrompt(BuildSummarizerPrompt2, args))
	p.WriteString(sourcePrompt(BuildSummarizerPrompt3, args))
	p.WriteString(BuildSummarizerPrompt4)
	budget := DraftInlineCap
	for _, draft := range drafts {
		p.WriteString(sourcePrompt(BuildSummarizerPrompt5, map[string]string{"path": draft.Path}))
		if budget == 0 {
			p.WriteString(BuildSummarizerPrompt6)
			continue
		}
		chunk, truncated := CapChars(draft.Content, budget)
		budget -= len([]rune(chunk))
		p.WriteString(chunk)
		if truncated {
			p.WriteString(BuildSummarizerPrompt7)
		} else {
			p.WriteByte('\n')
		}
	}
	return p.String()
}
func BuildRefinePrompt(userPrompt string, vaultID int64, path, hash string, content *string, okf bool, inline *string) string {
	args := map[string]string{"vault_id": strconv.FormatInt(vaultID, 10), "path": path, "hash": hash, "user_prompt": userPrompt, "REFINE_INLINE_CAP": strconv.Itoa(RefineInlineCap)}
	if content == nil {
		return sourcePrompt(BuildRefinePrompt0, args)
	}
	inlined, truncated := CapChars(*content, RefineInlineCap)
	args["inlined"] = inlined
	args["trunc"] = ""
	if truncated {
		args["trunc"] = "; TRUNCATED here"
	}
	var p strings.Builder
	p.WriteString(sourcePrompt(BuildRefinePrompt1, args))
	if okf {
		p.WriteString(BuildRefinePrompt2)
	}
	p.WriteString(DocsStepRules)
	p.WriteString(OKFBlock(okf, inline))
	p.WriteString(sourcePrompt(BuildRefinePrompt3, args))
	return p.String()
}
func BuildReviewerPrompt(originalRequest string, vaultID int64, targetDir string, iteration uint8, skill string, focus *string, packagePath, resultsPath string) string {
	extra := ""
	if focus != nil {
		if trimmed := strings.TrimSpace(*focus); trimmed != "" {
			extra = sourcePrompt(BuildReviewerPrompt0, map[string]string{"value": trimmed})
		}
	}
	return sourcePrompt(BuildReviewerPrompt1, map[string]string{"iteration": strconv.Itoa(int(iteration)), "target": DirDisplay(targetDir), "vault_id": strconv.FormatInt(vaultID, 10), "skill": skill, "package_path": packagePath, "focus": extra, "results_path": resultsPath, "rules": DocsStepRules, "original_request": originalRequest})
}
func BuildRevisionPrompt(originalRequest string, vaultID int64, targetDir string, iteration uint8, findings []Finding, resultsPath string) string {
	if findings == nil {
		findings = []Finding{}
	}
	text := "[]"
	if raw, e := orderedjson.Marshal(findings); e == nil {
		var pretty bytes.Buffer
		if json.Indent(&pretty, raw, "", "  ") == nil {
			text = pretty.String()
		}
	}
	return sourcePrompt(BuildRevisionPrompt0, map[string]string{"iteration": strconv.Itoa(int(iteration)), "target": DirDisplay(targetDir), "vault_id": strconv.FormatInt(vaultID, 10), "results_path": resultsPath, "rules": DocsStepRules, "original_request": originalRequest, "findings_json": text})
}
func promptObjectGet(value any, key string) (any, bool) {
	switch v := value.(type) {
	case *orderedjson.Object:
		return v.Get(key)
	case map[string]any:
		x, ok := v[key]
		return x, ok
	default:
		return nil, false
	}
}
func ParseResults(content string) ([]string, bool) {
	v, e := orderedjson.Decode([]byte(strings.TrimSpace(content)))
	if e != nil {
		var ok bool
		v, ok = textutil.ExtractJSON(content)
		if !ok {
			return nil, false
		}
	}
	a, ok := v.([]any)
	if !ok {
		vv, exists := promptObjectGet(v, "written")
		if !exists {
			return nil, false
		}
		a, ok = vv.([]any)
		if !ok {
			return nil, false
		}
	}
	seen := map[string]bool{}
	out := []string{}
	for _, item := range a {
		s, ok := item.(string)
		if !ok {
			continue
		}
		s = strings.TrimSpace(s)
		for strings.HasPrefix(s, "./") {
			s = strings.TrimPrefix(s, "./")
		}
		s = strings.TrimLeft(s, "/")
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, true
}
func WrittenFallback(before, after map[string]struct{}, targetDir string) []string {
	prefix := ""
	if targetDir != "" {
		prefix = targetDir + "/"
	}
	out := []string{}
	for p := range after {
		if _, ok := before[p]; !ok && strings.HasPrefix(p, prefix) && !strings.HasPrefix(p, "_drafts/") {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// sourcePrompt implements Rust's named interpolation and doubled literal braces.
// Values are appended verbatim and are never interpreted as a second template.
func sourcePrompt(template string, args map[string]string) string {
	var b strings.Builder
	for i := 0; i < len(template); {
		if template[i] == '{' {
			if i+1 < len(template) && template[i+1] == '{' {
				b.WriteByte('{')
				i += 2
				continue
			}
			end := strings.IndexByte(template[i+1:], '}')
			if end < 0 {
				panic("unterminated source prompt placeholder")
			}
			end += i + 1
			key := template[i+1 : end]
			value, ok := args[key]
			if !ok {
				panic("missing source prompt placeholder: " + key)
			}
			b.WriteString(value)
			i = end + 1
			continue
		}
		if template[i] == '}' && i+1 < len(template) && template[i+1] == '}' {
			b.WriteByte('}')
			i += 2
			continue
		}
		b.WriteByte(template[i])
		i++
	}
	return b.String()
}
