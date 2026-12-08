package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"otto/internal/browserhttp"
	"otto/internal/browserlive"
	"otto/internal/spa"
)

const browserPlannerBudget = 200 * time.Millisecond
const browserPlannerFrame = 8 * 1024

type browserWorkerExecutor func(context.Context, string, spa.VerifiedFirstPartyWorker, []byte) ([]byte, error)

type browserHistoryFacts struct {
	Index      int64 `json:"index"`
	EntryCount int64 `json:"entry_count"`
}

type browserPlannerInput struct {
	Operation string                     `json:"operation"`
	TabPatch  *browserhttp.TabPatchFacts `json:"tab_patch,omitempty"`
	History   *browserHistoryFacts       `json:"history,omitempty"`
}

// selectedBrowserWorker uses the installed UI authority and a shared,
// nonblocking limit for both projections. Older workers can decline either.
func selectedBrowserWorker(packages *spa.FirstPartyPluginUI, tempDir string, execute browserWorkerExecutor) (browserhttp.TabPatchPlanner, browserlive.HistoryControlsProjector) {
	if packages == nil {
		return nil, nil
	}
	if execute == nil {
		execute = callSelectedSavedPlanner
	}
	permit := make(chan struct{}, 1)
	call := func(ctx context.Context, input browserPlannerInput) json.RawMessage {
		if ctx.Err() != nil {
			return nil
		}
		request := struct {
			Version int                 `json:"version"`
			Input   browserPlannerInput `json:"input"`
		}{Version: 1, Input: input}
		wire, err := json.Marshal(request)
		if err != nil || len(wire)+1 > browserPlannerFrame {
			return nil
		}
		select {
		case permit <- struct{}{}:
			defer func() { <-permit }()
		default:
			return nil
		}
		ctx, cancel := context.WithTimeout(ctx, browserPlannerBudget)
		defer cancel()
		selected, ok := packages.ResolveActive("browser")
		if !ok || selected.Worker.Path == "" || ctx.Err() != nil {
			return nil
		}
		// The shared launcher executes a bounded private copy checked against
		// the attested digest.
		reply, err := execute(ctx, tempDir, selected.Worker, append(wire, '\n'))
		if err != nil || len(reply) > browserPlannerFrame || !bytes.HasSuffix(reply, []byte("\n")) ||
			bytes.ContainsAny(reply[:len(reply)-1], "\r\n") {
			return nil
		}
		current, ok := packages.ResolveActive("browser")
		if !ok || current.Version != selected.Version || current.Worker != selected.Worker || ctx.Err() != nil {
			return nil
		}
		envelope, ok := uniqueSavedPlanObject(reply[:len(reply)-1])
		if !ok || len(envelope) != 2 || string(envelope["version"]) != "1" {
			return nil
		}
		return envelope["output"]
	}

	planTab := func(ctx context.Context, facts browserhttp.TabPatchFacts) (browserhttp.TabPatchPlan, bool) {
		if len(facts.CurrentTitle) > browserPlannerFrame ||
			(facts.Title != nil && len(*facts.Title) > browserPlannerFrame) {
			return browserhttp.TabPatchPlan{}, false
		}
		return decodeBrowserTabPlan(call(ctx, browserPlannerInput{Operation: "plan_tab_patch", TabPatch: &facts}))
	}
	projectHistory := func(ctx context.Context, index, count int64) (bool, bool, bool) {
		return decodeBrowserHistory(call(ctx, browserPlannerInput{
			Operation: "project_history",
			History:   &browserHistoryFacts{Index: index, EntryCount: count},
		}))
	}
	return planTab, projectHistory
}

func decodeBrowserTabPlan(output json.RawMessage) (browserhttp.TabPatchPlan, bool) {
	var plan browserhttp.TabPatchPlan
	fields, ok := uniqueSavedPlanObject(output)
	if !ok || len(fields) != 2 || fields["title"] == nil ||
		(string(fields["fetch_reader_title"]) != "true" && string(fields["fetch_reader_title"]) != "false") {
		return plan, false
	}
	if err := json.Unmarshal(output, &plan); err != nil {
		return plan, false
	}
	return plan, true
}

func decodeBrowserHistory(output json.RawMessage) (back, forward, ok bool) {
	fields, valid := uniqueSavedPlanObject(output)
	if !valid || len(fields) != 3 || string(fields["target"]) != "null" {
		return false, false, false
	}
	b, f := string(fields["can_go_back"]), string(fields["can_go_forward"])
	if (b != "true" && b != "false") || (f != "true" && f != "false") {
		return false, false, false
	}
	return b == "true", f == "true", true
}
