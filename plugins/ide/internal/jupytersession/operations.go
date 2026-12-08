package jupyter

import (
	"encoding/json"
	"errors"
	"sort"
	"time"
)

type execution struct {
	id       uint64
	wireID   string
	runID    string
	timeout  time.Duration
	deadline time.Time
	idle     bool
	reply    json.RawMessage
}

type inputRequest struct {
	execID uint64
	header header
}

type debugRequest struct {
	id       uint64
	timeout  time.Duration
	deadline time.Time
}

type OutputMessage struct {
	RunID   string
	Type    string
	Content json.RawMessage
}

type Prompt struct {
	ExecuteID uint64
	RunID     string
	Prompt    string
	Password  bool
}

type ExecuteResult struct {
	Status         string
	ExecutionCount uint32
	ExitCode       *int
}

type ControlResult struct {
	OK      bool
	Message string
}

func (g *Generation) Execute(id uint64, runID, code string, timeout *time.Duration, now time.Time) ([]Effect, error) {
	if err := g.request(id); err != nil {
		return nil, err
	}
	if g.phase == Dead {
		return nil, g.deadError()
	}
	if g.phase != Ready || g.run != nil {
		return nil, errors.New("Jupyter generation cannot accept another execute")
	}
	var limit time.Duration
	if timeout != nil {
		limit = *timeout
		if limit <= 0 {
			return nil, errors.New("invalid Jupyter deadline")
		}
	}
	payload := struct {
		Code            string   `json:"code"`
		Silent          bool     `json:"silent"`
		StoreHistory    bool     `json:"store_history"`
		UserExpressions struct{} `json:"user_expressions"`
		AllowStdin      bool     `json:"allow_stdin"`
		StopOnError     bool     `json:"stop_on_error"`
	}{Code: code, StoreHistory: true, AllowStdin: true, StopOnError: true}
	out, err := g.write(Shell, writeExecute, id, "execute_request", nil, payload, now)
	if err != nil {
		return nil, err
	}
	g.run = &execution{id: id, wireID: out.MessageID, runID: runID, timeout: limit}
	return []Effect{out}, nil
}

// The Rust host still owns notebook output shaping. Only matched kernel output
// events are forwarded. A completed shell reply alone never finishes execution.
func (g *Generation) receiveExecution(channel Channel, incoming message) []Effect {
	run := g.run
	msgType := incoming.header.Type
	switch {
	case channel == Shell && msgType == "execute_reply":
		run.reply = incoming.content
	case channel == IOPub && msgType == "status":
		var payload struct {
			State string `json:"execution_state"`
		}
		if json.Unmarshal(incoming.content, &payload) == nil && payload.State == "idle" {
			run.idle = true
		}
	case channel == IOPub:
		switch msgType {
		case "stream", "display_data", "execute_result", "update_display_data", "clear_output", "error":
			return []Effect{notice("execute_event", run.id, OutputMessage{run.runID, msgType, incoming.content})}
		}
	case channel == Stdin && msgType == "input_request":
		var prompt struct {
			Text     string `json:"prompt"`
			Password bool   `json:"password"`
		}
		_ = json.Unmarshal(incoming.content, &prompt)
		g.input = &inputRequest{execID: run.id, header: incoming.header}
		return []Effect{notice("input_request", 0, Prompt{run.id, run.runID, prompt.Text, prompt.Password})}
	}
	if run.reply != nil && run.idle {
		return g.finishExecution("", nil)
	}
	return nil
}

func (g *Generation) finishExecution(status string, code *int) []Effect {
	run := g.run
	g.run = nil
	delete(g.writes, run.wireID)
	var reply struct {
		Status string `json:"status"`
		Count  uint64 `json:"execution_count"`
	}
	_ = json.Unmarshal(run.reply, &reply)
	if status == "" {
		status = reply.Status
		if status == "" {
			status = "ok"
		}
	}
	return append(g.clearInput(), notice("execute_done", run.id, ExecuteResult{status, uint32(reply.Count), cloneCode(code)}))
}

func (g *Generation) rejectRun(reason, detail string) []Effect {
	run := g.run
	g.run = nil
	delete(g.writes, run.wireID)
	return append(g.clearInput(), notice("execute_failed", run.id, Failure{Reason: reason, Message: detail}))
}

func (g *Generation) clearInput() []Effect {
	if g.input == nil {
		return nil
	}
	execID := g.input.execID
	g.input = nil
	return []Effect{notice("input_done", 0, execID)}
}

// CancelWait discards only a matching waiter. The separate interrupt command
// owns cancellation sent to the real kernel.
func (g *Generation) CancelWait(id, execID uint64) ([]Effect, error) {
	if err := g.request(id); err != nil {
		return nil, err
	}
	matched := g.run != nil && g.run.id == execID
	var out []Effect
	if matched {
		out = g.rejectRun("cancelled", "notebook execute wait cancelled")
	}
	return append(out, notice("cancel_wait_done", id, matched)), nil
}

func (g *Generation) Input(id uint64, value string, now time.Time) ([]Effect, error) {
	if err := g.request(id); err != nil {
		return nil, err
	}
	if g.input == nil {
		return []Effect{notice("input_response", id, false)}, nil
	}
	input := g.input
	g.input = nil
	out, err := g.write(Stdin, writeInput, id, "input_reply", &input.header, map[string]string{
		"value": value, "status": "ok",
	}, now)
	if err != nil {
		return nil, err
	}
	pending := g.writes[out.MessageID]
	pending.executeID = input.execID
	g.writes[out.MessageID] = pending
	return []Effect{out}, nil
}

func (g *Generation) Interrupt(id uint64, now time.Time) ([]Effect, error) {
	if err := g.request(id); err != nil {
		return nil, err
	}
	if g.phase != Ready && g.phase != Dead {
		return nil, errors.New("Jupyter generation cannot interrupt in this phase")
	}
	out := g.clearInput()
	if g.config.InterruptMode == SignalInterrupt {
		if !g.exited && g.lease != "" {
			out = append(out, Action{Kind: SignalKernel, Lease: g.lease})
		}
		return append(out, g.armInterrupt(id, now)...), nil
	}
	if !g.connected {
		return append(out, notice("interrupt_done", id, ControlResult{false, "Couldn't send interrupt_request: kernel control channel closed"})), nil
	}
	write, err := g.write(Control, writeInterrupt, id, "interrupt_request", nil, struct{}{}, now)
	if err != nil {
		return out, err
	}
	return append(out, write), nil
}

func (g *Generation) armInterrupt(id uint64, now time.Time) []Effect {
	if g.status.State != "busy" {
		return []Effect{notice("interrupt_done", id, ControlResult{true, "Interrupted"})}
	}
	g.interrupts[id] = now.Add(interruptTimeout)
	return nil
}

func orderedRequests(requests map[uint64]time.Time) []uint64 {
	ids := make([]uint64, 0, len(requests))
	for id := range requests {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func orderedDebug(requests map[string]*debugRequest) []string {
	ids := make([]string, 0, len(requests))
	for id := range requests {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return requests[ids[i]].id < requests[ids[j]].id })
	return ids
}

func (g *Generation) completeInterrupts() []Effect {
	var out []Effect
	for _, id := range orderedRequests(g.interrupts) {
		out = append(out, notice("interrupt_done", id, ControlResult{true, "Interrupted"}))
		delete(g.interrupts, id)
	}
	return out
}

func (g *Generation) Debug(id uint64, request json.RawMessage, timeout time.Duration, now time.Time) ([]Effect, error) {
	if err := g.request(id); err != nil {
		return nil, err
	}
	if g.phase != Ready || !g.status.Debugger {
		return nil, errors.New("Jupyter debugger is unavailable")
	}
	if timeout <= 0 {
		timeout = debugTimeout
	}
	var content map[string]json.RawMessage
	if json.Unmarshal(request, &content) != nil || content == nil {
		return nil, errors.New("invalid Jupyter debug request")
	}
	if _, supplied := content["seq"]; !supplied {
		g.debugSeq++
		seq, err := json.Marshal(g.debugSeq)
		if err != nil {
			return nil, err
		}
		content["seq"] = seq
	}
	out, err := g.write(Control, writeDebug, id, "debug_request", nil, content, now)
	if err != nil {
		return nil, err
	}
	g.debug[out.MessageID] = &debugRequest{id: id, timeout: timeout}
	return []Effect{out}, nil
}

func (g *Generation) Stop(id uint64, restart bool, grace time.Duration, now time.Time) ([]Effect, error) {
	if err := g.request(id); err != nil {
		return nil, err
	}
	if g.phase == Stopped {
		return []Effect{notice("stopped", id, StopResult{Reaped: true, RemovedConnectionFile: true})}, nil
	}
	if g.phase == Stopping || g.phase == ReleasingAttempt {
		return nil, errors.New("Jupyter teardown already in progress")
	}
	if grace <= 0 {
		grace = 3 * time.Second
		if restart {
			grace = 5 * time.Second
		}
	}
	g.phase, g.stopID, g.stopGrace = Stopping, id, grace
	var out []Effect
	out = append(out, g.clearInput()...)
	if g.cleaned {
		g.phase = Stopped
		return append(out, notice("stopped", id, StopResult{Reaped: true, RemovedConnectionFile: true})), nil
	}
	if g.exited || !g.connected || g.cleanupRequired {
		return append(out, g.clean(!g.exited)...), nil
	}
	write, err := g.write(Control, writeStop, id, "shutdown_request", nil, map[string]bool{"restart": restart}, now)
	if err != nil {
		g.stopBy = now.Add(grace)
		return out, err
	}
	return append(out, write), nil
}

// CompleteSend applies one result from the transport driver. The driver should
// acknowledge the send before delivering responses from that same outbound write.
func (g *Generation) CompleteSend(lease, wireID string, sendErr error, now time.Time) []Effect {
	if !g.owns(lease) || g.phase == Stopped || g.phase == ReleasingAttempt {
		return nil
	}
	write, pending := g.writes[wireID]
	if !pending {
		return nil
	}
	delete(g.writes, wireID)
	switch write.kind {
	case writeInfo:
		if sendErr != nil {
			return g.startupFailed("kernel_info", "kernel_info: "+sendErr.Error(), nil)
		}
		if g.info.id == wireID {
			g.info.deadline = now.Add(readyRound)
		}
	case writeExecute:
		if g.run == nil || g.run.wireID != wireID {
			return nil
		}
		if sendErr != nil {
			return g.rejectRun("send", "send execute_request: "+sendErr.Error())
		}
		if g.run.timeout > 0 {
			g.run.deadline = now.Add(g.run.timeout)
		}
	case writeInput:
		if sendErr != nil {
			return []Effect{notice("input_failed", write.request, Failure{Reason: "send", Message: "send input_reply: " + sendErr.Error()})}
		}
		return []Effect{notice("input_done", 0, write.executeID), notice("input_response", write.request, true)}
	case writeInterrupt:
		if sendErr != nil {
			return []Effect{notice("interrupt_done", write.request, ControlResult{false, "Couldn't send interrupt_request: " + sendErr.Error()})}
		}
		return g.armInterrupt(write.request, now)
	case writeDebug:
		if request := g.debug[wireID]; request != nil {
			if sendErr != nil {
				delete(g.debug, wireID)
				return []Effect{notice("debug_failed", write.request, Failure{Reason: "send", Message: "send debug_request: " + sendErr.Error()})}
			}
			request.deadline = now.Add(request.timeout)
		}
	case writeStop:
		// Native shutdown waits for exit even when sending the control request fails.
		g.stopBy = now.Add(g.stopGrace)
	}
	return nil
}

func (g *Generation) failPendingWrites() []Effect {
	pending := make([]pendingWrite, 0, len(g.writes))
	for _, write := range g.writes {
		pending = append(pending, write)
	}
	clear(g.writes)
	sort.Slice(pending, func(i, j int) bool { return pending[i].request < pending[j].request })
	var out []Effect
	for _, write := range pending {
		switch write.kind {
		case writeInput:
			out = append(out, notice("input_failed", write.request,
				Failure{Reason: "closed", Message: "kernel stdin channel closed"}))
		case writeInterrupt:
			out = append(out, notice("interrupt_done", write.request,
				ControlResult{false, "Couldn't send interrupt_request: kernel control channel closed"}))
		}
	}
	return out
}

func (g *Generation) advanceOperations(now time.Time) []Effect {
	var out []Effect
	if g.run != nil && isDue(now, g.run.deadline) {
		out = append(out, g.rejectRun("timeout", "notebook cell timed out")...)
	}
	for _, id := range orderedRequests(g.interrupts) {
		if isDue(now, g.interrupts[id]) {
			delete(g.interrupts, id)
			out = append(out, notice("interrupt_done", id, ControlResult{
				false, "The kernel didn't stop. Restart it to stop the cell.",
			}))
		}
	}
	for _, id := range orderedDebug(g.debug) {
		if request := g.debug[id]; isDue(now, request.deadline) {
			delete(g.debug, id)
			delete(g.writes, id)
			out = append(out, notice("debug_failed", request.id,
				Failure{Reason: "timeout", Message: "the kernel's debugger didn't answer"}))
		}
	}
	return out
}
