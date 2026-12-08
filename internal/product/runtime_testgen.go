package product

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/productrepo"
	"otto/internal/serdejson"
	"otto/internal/textutil"
	"path/filepath"
	"time"
)

type GenTestcase struct {
	Title         string   `json:"title"`
	Category      string   `json:"category"`
	Priority      string   `json:"priority"`
	Preconditions []string `json:"preconditions"`
	Steps         []string `json:"steps"`
	Expected      string   `json:"expected"`
}
type GenTestcases struct {
	Testcases []GenTestcase `json:"testcases"`
}

var generatedCaseSchema = serdejson.Schema{Name: "GenTestcase", Fields: []serdejson.Field{stringField("title", false), stringField("category", false), stringField("priority", true), stringsField("preconditions", true), stringsField("steps", true), stringField("expected", true)}}
var generatedCasesSchema = serdejson.Schema{Name: "GenTestcases", Fields: []serdejson.Field{structsField("testcases", &generatedCaseSchema, false)}}

func extractGeneratedTestcases(raw string) (GenTestcases, bool) {
	var out GenTestcases
	_, ok := textutil.ExtractJSONWhere(raw, func(v any) bool {
		encoded, e := json.Marshal(v)
		if e != nil {
			return false
		}
		top, failure := serdejson.Parse(encoded, generatedCasesSchema)
		if failure != nil {
			return false
		}
		var items []json.RawMessage
		if json.Unmarshal(top["testcases"], &items) != nil {
			return false
		}
		cases := make([]GenTestcase, 0, len(items))
		for _, item := range items {
			fields, failure := serdejson.Parse(item, generatedCaseSchema)
			if failure != nil {
				return false
			}
			// This source struct has a custom default_priority in addition to Vec and
			// string defaults. Preserve field presence from the shared typed parser.
			for name, value := range map[string]json.RawMessage{"priority": json.RawMessage(`"medium"`), "preconditions": json.RawMessage(`[]`), "steps": json.RawMessage(`[]`), "expected": json.RawMessage(`""`)} {
				if _, present := fields[name]; !present {
					fields[name] = value
				}
			}
			encoded, e := json.Marshal(fields)
			if e != nil {
				return false
			}
			var testcase GenTestcase
			if json.Unmarshal(encoded, &testcase) != nil {
				return false
			}
			cases = append(cases, testcase)
		}
		out.Testcases = cases
		return true
	})
	return out, ok
}

// TestGenerationRequest has the same trusted launch fields as rewrite; the
// source route resolves provider/cwd and authorizes before invoking the runtime.
type TestGenerationRequest RewriteRequest

func (r *Runtime) RunGenerateTests(ctx context.Context, req TestGenerationRequest) error {
	_, e := completeStudio(ctx, r.tasks, func(work context.Context) (struct{}, error) { r.runGenerateTests(work, req); return struct{}{}, nil })
	return e
}
func (r *Runtime) runGenerateTests(ctx context.Context, req TestGenerationRequest) {
	cwd := SessionCWD(req.CWD, r.options.TempDir)
	story, e := r.options.Service.repo.GetStory(ctx, req.StoryID)
	if e != nil {
		slog.Warn("product test generation get story", "error", e)
		return
	}
	id := core.NewID()
	contextPath := filepath.Join(r.options.TempDir, "otto-product-tests-"+id+"-context.md")
	md := r.storyContextMD(ctx, req.StoryID, story.Title, req.Focus)
	md = r.appendAnswersAndSummary(ctx, req.StoryID, md)
	if e := os.WriteFile(contextPath, []byte(md), 0644); e != nil {
		slog.Warn("product test generation write context", "error", e)
	}
	outPath := filepath.Join(r.options.TempDir, "otto-product-tests-"+id+".json")
	prompt := AugmentWithOutPath(BuildTestsPrompt(r.skillBody("story-test-cases"), contextPath), outPath)
	if e := TrustSessionCWD(r.trust, req.Provider, cwd, r.options.TempDir); e != nil {
		slog.Warn("product test generation trust", "error", e)
	}
	result := r.options.Host.RunAgentWithRecovery(ctx, req.Workspace, req.UserID, LensRequest{Provider: req.Provider, Model: req.Model, Work: storyWork(req.StoryID), CWD: cwd, Prompt: prompt, OutPath: outPath, Timeout: 300 * time.Second, Appearance: AnalysisAppearance(req.Provider)})
	r.persistTestGenerationResult(ctx, req.Workspace.ID, story, result)
}
func (r *Runtime) persistTestGenerationResult(ctx context.Context, workspace string, story productrepo.ProductStory, result LensRunResult) {
	var parsed GenTestcases
	ok := false
	if result.Raw != nil {
		parsed, ok = extractGeneratedTestcases(*result.Raw)
	}
	status := "error"
	if ok {
		run, e := r.options.Service.repo.CreateTestcaseRun(ctx, story.ID, story.CreatedBy)
		if e != nil {
			slog.Warn("product test generation create run", "error", e)
			_, _ = r.options.Service.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "tests", Kind: "tests_error", Summary: fmt.Sprintf("test generation failed (db): %v", e)})
			return
		}
		for i, testcase := range parsed.Testcases {
			steps, _ := json.Marshal(map[string]any{"preconditions": testcase.Preconditions, "steps": testcase.Steps, "expected": testcase.Expected})
			if _, e := r.options.Service.repo.AddTestcase(ctx, productrepo.NewTestcase{RunID: run.ID, StoryID: story.ID, Title: testcase.Title, Category: testcase.Category, Priority: testcase.Priority, StepsJSON: string(steps), OrderIdx: int64(i)}); e != nil {
				slog.Warn("product test generation add case", "index", i, "error", e)
			}
		}
		stage := "tests_drafted"
		if _, e := r.options.Service.repo.UpdateStory(ctx, story.ID, productrepo.StoryPatch{Stage: &stage}); e != nil {
			slog.Warn("product test generation stage", "error", e)
		}
		if _, e := r.options.Service.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "tests", Kind: "tests_drafted", Summary: fmt.Sprintf("test cases generated: %d case(s) drafted", len(parsed.Testcases))}); e != nil {
			slog.Warn("product test generation event", "error", e)
		}
		status = "done"
	} else {
		reason := "test generation session failed (timeout/exit/start failure)"
		if !result.Errored {
			n := 0
			if result.Raw != nil {
				n = len(*result.Raw)
			}
			reason = fmt.Sprintf("test generation agent returned unparseable output (len=%d)", n)
		}
		slog.Warn("product test generation failed", "reason", reason)
		_, _ = r.options.Service.repo.AddEvent(ctx, productrepo.NewEvent{StoryID: story.ID, Section: "tests", Kind: "tests_error", Summary: reason})
	}
	_, _ = r.options.Host.options.Events.Publish(events.ProductChanged{WorkspaceID: workspace, StoryID: story.ID, Section: "testcases", Status: status})
}
