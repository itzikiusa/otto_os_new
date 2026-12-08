package apiclient

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
)

func validateAutomation(options StartApiAutomationRunReq, steps int) error {
	if steps == 0 {
		return invalid("Add at least one saved request before running.")
	}
	rows := max(len(options.Dataset), 1)
	if steps > 1000 || rows > 1000/steps {
		return invalid("A run supports at most 1000 request executions across dataset rows.")
	}
	if len(jsonText(options.Dataset)) > 1024*1024 {
		return invalid("Dataset exceeds 1 MiB.")
	}
	return nil
}

type automationInputs struct {
	steps       []any
	requests    []Request
	initialVars map[string]any
	binding     *StepSecretBinding
	secrets     []string
	dataset     []map[string]any
}

func (engine *AutomationEngine) Start(parent context.Context, wid, id string, actor Actor, options StartApiAutomationRunReq) (AutomationRun, error) {
	engine.mu.Lock()
	if engine.closing || engine.lifetime.Err() != nil {
		engine.mu.Unlock()
		return AutomationRun{}, ErrAutomationClosed
	}
	engine.workers.Add(1)
	engine.mu.Unlock()
	transferred := false
	defer func() {
		if !transferred {
			engine.workers.Done()
		}
	}()
	prep, cancel := context.WithCancel(parent)
	joined := make(chan struct{})
	stop := context.AfterFunc(engine.lifetime, func() { defer close(joined); cancel() })
	defer func() {
		if !stop() {
			<-joined
		}
		cancel()
	}()
	ctx, finish, err := engine.executor.operation(prep)
	if err != nil {
		return AutomationRun{}, err
	}
	defer finish()
	automation, err := engine.executor.repo.GetAutomation(ctx, wid, id)
	if err != nil {
		return AutomationRun{}, err
	}
	steps, _ := automation.Steps.([]any)
	if err = validateAutomation(options, len(steps)); err != nil {
		return AutomationRun{}, err
	}
	vars, environment, blob, err := engine.executor.repo.environmentState(ctx, wid, options.EnvironmentID, true, engine.executor)
	if err != nil {
		return AutomationRun{}, err
	}
	binding, err := engine.executor.stepBinding(ctx, wid, actor.Agent, vars, environment, blob)
	if err != nil {
		return AutomationRun{}, err
	}
	inputs := automationInputs{steps: steps, initialVars: vars, binding: binding, secrets: blobValues(blob)}
	snapshot := make([]any, 0, len(steps))
	for _, rawStep := range steps {
		step, _ := rawStep.(map[string]any)
		requestID := stringField(step, "request_id", "")
		request, err := engine.executor.repo.GetRequest(ctx, wid, requestID)
		if err != nil {
			return AutomationRun{}, err
		}
		inputs.requests = append(inputs.requests, request)
		inputs.secrets = append(inputs.secrets, blobValues(loadBlob(engine.executor.secrets, RequestSecretRef(requestID)))...)
		snapshot = append(snapshot, map[string]any{"request_id": requestID, "name": request.Name, "method": request.Method, "url": request.URL, "updated_at": request.UpdatedAt, "assertions": step["assertions"], "extract": step["extract"]})
	}
	// Snapshot dataset and scalar secrets before returning, so caller mutation
	// cannot change an admitted background job or its diagnostic redaction.
	for _, row := range options.Dataset {
		copied, _ := normalizeValue(row)
		if row == nil {
			copied = map[string]any{}
		}
		inputs.dataset = append(inputs.dataset, copied.(map[string]any))
		for _, value := range row {
			if text, ok := value.(string); ok {
				inputs.secrets = append(inputs.secrets, text)
			}
		}
	}
	run := AutomationRun{ID: core.NewID(), WorkspaceID: wid, AutomationID: id, CreatedBy: actor.UserID, Status: "running", CreatedAt: chronotime.Now().RFC3339(), StopOnFailure: options.StopOnFailure, DatasetRows: uint64(max(len(options.Dataset), 1)), Snapshot: scrubSavedJSON(decodeValue(jsonText(snapshot)), inputs.secrets), Report: RunResult{AutomationID: id, Steps: []RunStepResult{}}, ResultRows: []uint64{}, ResultIDs: []string{}}
	if environment != nil {
		run.EnvironmentID = &environment.ID
	}
	if err = engine.executor.repo.SaveRunHeader(ctx, run); err != nil {
		return AutomationRun{}, err
	}
	worker, finishWorker, err := engine.executor.operation(engine.lifetime)
	if err != nil {
		return AutomationRun{}, err
	} // Critical boot recovery retains this saved running header; never replay.
	worker, cancelWorker := context.WithCancel(worker)
	live := &liveAutomation{cancel: cancelWorker, done: make(chan struct{})}
	engine.mu.Lock()
	engine.live[run.ID] = live
	engine.mu.Unlock()
	transferred = true
	go func() {
		defer engine.workers.Done()
		defer finishWorker()
		defer cancelWorker()
		final := engine.execute(worker, live, run, inputs)
		engine.mu.Lock()
		delete(engine.live, run.ID)
		close(live.done)
		engine.mu.Unlock()
		engine.publishProgress(final)
	}()
	return run, nil
}
