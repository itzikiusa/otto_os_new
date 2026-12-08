package idedap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

type Thread struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type Frame struct {
	ID                          int64   `json:"id"`
	Name                        string  `json:"name"`
	Path                        *string `json:"path,omitempty"`
	Line                        uint32  `json:"line"`
	Column                      uint32  `json:"column"`
	InstructionPointerReference *string `json:"instruction_pointer_reference,omitempty"`
}

type Scope struct {
	Name               string     `json:"name"`
	VariablesReference int64      `json:"variables_reference"`
	Variables          []Variable `json:"variables"`
}

type Variable struct {
	Name               string  `json:"name"`
	Value              string  `json:"value"`
	Type               *string `json:"var_type,omitempty"`
	VariablesReference int64   `json:"variables_reference"`
	IndexedVariables   *uint64 `json:"indexed_variables,omitempty"`
	MemoryReference    *string `json:"memory_reference,omitempty"`
}

type Stop struct {
	StopSeq           uint32   `json:"stop_seq"`
	StoppedReason     *string  `json:"stopped_reason"`
	ActiveThread      *int64   `json:"active_thread_id"`
	ActiveFrame       *int64   `json:"active_frame_id"`
	PausedFile        *string  `json:"paused_file"`
	PausedLine        *uint32  `json:"paused_line"`
	SelectedFrameFile *string  `json:"selected_frame_file,omitempty"`
	SelectedFrameLine *uint32  `json:"selected_frame_line,omitempty"`
	Threads           []Thread `json:"threads"`
	StackFrames       []Frame  `json:"stack_frames"`
	Scopes            []Scope  `json:"scopes"`
}

// InspectStop uses a context owned by this stop generation. The controller
// cancels it on resume or Stop and checks the generation before publishing.
// Adapter source paths are display metadata and grant no file permissions.
func (p *Peer) InspectStop(ctx context.Context, notice Message, generation uint32) (Stop, error) {
	result := Stop{StopSeq: generation, Threads: []Thread{}, StackFrames: []Frame{}, Scopes: []Scope{}}
	if notice.Type != "event" || notice.Event != "stopped" || generation == 0 {
		return result, errors.New("invalid DAP stop event")
	}
	var stopped struct {
		ThreadID *int64  `json:"threadId"`
		Reason   *string `json:"reason"`
	}
	if len(notice.Body) > 0 && json.Unmarshal(notice.Body, &stopped) != nil {
		return result, errors.New("invalid DAP stop body")
	}
	result.StoppedReason = stopped.Reason
	threads, err := inspectReply[struct {
		Threads []Thread `json:"threads"`
	}](ctx, p, "threads", nil)
	if err != nil {
		return result, err
	}
	for _, thread := range threads.Threads {
		if thread.Name == "" {
			thread.Name = "Thread"
		}
		result.Threads = append(result.Threads, thread)
	}
	result.ActiveThread = stopped.ThreadID
	if result.ActiveThread == nil && len(result.Threads) > 0 {
		result.ActiveThread = &result.Threads[0].ID
	}
	if result.ActiveThread == nil {
		return result, ctx.Err()
	}
	result.StackFrames, err = p.StackFrames(ctx, *result.ActiveThread)
	if err != nil {
		return result, err
	}
	top := TopSourceFrame(result.StackFrames)
	if top == nil {
		return result, ctx.Err()
	}
	result.ActiveFrame = &top.ID
	result.PausedFile, result.PausedLine = top.Path, &top.Line
	result.SelectedFrameFile, result.SelectedFrameLine = top.Path, &top.Line
	result.Scopes, err = p.FrameScopes(ctx, top.ID)
	return result, err
}

func (p *Peer) StackFrames(ctx context.Context, thread int64) ([]Frame, error) {
	stack, err := inspectReply[struct {
		Frames []struct {
			ID                          int64   `json:"id"`
			Name                        string  `json:"name"`
			Line                        *uint32 `json:"line"`
			Column                      *uint32 `json:"column"`
			InstructionPointerReference *string `json:"instructionPointerReference"`
			Source                      *struct {
				Path *string `json:"path"`
			} `json:"source"`
		} `json:"stackFrames"`
	}](ctx, p, "stackTrace", map[string]int64{"threadId": thread, "startFrame": 0, "levels": 32})
	if err != nil {
		return nil, err
	}
	frames := make([]Frame, 0, len(stack.Frames))
	for _, item := range stack.Frames {
		frame := Frame{
			ID: item.ID, Name: item.Name, Line: 1, Column: 1,
			InstructionPointerReference: item.InstructionPointerReference,
		}
		if frame.Name == "" {
			frame.Name = "(frame)"
		}
		if item.Line != nil {
			frame.Line = *item.Line
		}
		if item.Column != nil {
			frame.Column = *item.Column
		}
		if item.Source != nil && item.Source.Path != nil && *item.Source.Path != "" {
			frame.Path = item.Source.Path
		}
		frames = append(frames, frame)
	}
	return frames, ctx.Err()
}

func TopSourceFrame(frames []Frame) *Frame {
	for i := range frames {
		if frames[i].Path != nil {
			return &frames[i]
		}
	}
	if len(frames) > 0 {
		return &frames[0]
	}
	return nil
}

func (p *Peer) FrameScopes(ctx context.Context, frame int64) ([]Scope, error) {
	scopes, err := inspectReply[struct {
		Scopes []struct {
			Name               string `json:"name"`
			VariablesReference int64  `json:"variablesReference"`
		} `json:"scopes"`
	}](ctx, p, "scopes", map[string]int64{"frameId": frame})
	if err != nil {
		return nil, err
	}
	out := make([]Scope, 0, len(scopes.Scopes))
	for _, scope := range scopes.Scopes {
		out = append(out, Scope{
			Name: scope.Name, VariablesReference: scope.VariablesReference, Variables: []Variable{},
		})
	}
	return out, ctx.Err()
}

// Variables expands one adapter reference for the still-current stop. The IDE
// session must authorize the caller and reject stale stop state before use.
func (p *Peer) Variables(ctx context.Context, reference int64) ([]Variable, error) {
	if reference <= 0 {
		return nil, errors.New("invalid DAP variable reference")
	}
	list, err := inspectReply[struct {
		Variables []struct {
			Name               string  `json:"name"`
			Value              string  `json:"value"`
			Type               *string `json:"type"`
			VariablesReference int64   `json:"variablesReference"`
			IndexedVariables   *uint64 `json:"indexedVariables"`
			MemoryReference    *string `json:"memoryReference"`
		} `json:"variables"`
	}](ctx, p, "variables", map[string]int64{"variablesReference": reference})
	if err != nil {
		return nil, err
	}
	out := make([]Variable, 0, len(list.Variables))
	for _, item := range list.Variables {
		out = append(out, Variable(item))
	}
	return out, ctx.Err()
}

type Evaluation struct {
	Result             string  `json:"result"`
	Type               *string `json:"var_type,omitempty"`
	VariablesReference int64   `json:"variables_reference"`
}

func (p *Peer) Evaluate(ctx context.Context, expression string, frame int64, kind string) (Evaluation, error) {
	reply, err := inspectReply[struct {
		Result             string  `json:"result"`
		Type               *string `json:"type"`
		VariablesReference int64   `json:"variablesReference"`
	}](ctx, p, "evaluate", map[string]any{"expression": expression, "frameId": frame, "context": kind})
	return Evaluation(reply), err
}

func inspectReply[T any](ctx context.Context, peer *Peer, command string, arguments any) (T, error) {
	var result T
	pending, err := peer.Send(ctx, command, arguments)
	if err != nil {
		return result, err
	}
	message, err := pending.Await(ctx)
	if err != nil {
		return result, err
	}
	if message.Success == nil || !*message.Success {
		return result, fmt.Errorf("DAP %s request was refused", command)
	}
	if len(message.Body) > 0 {
		if err := json.Unmarshal(message.Body, &result); err != nil {
			return result, fmt.Errorf("invalid DAP %s response", command)
		}
	}
	return result, ctx.Err()
}
