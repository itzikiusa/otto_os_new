package bridge

import (
	"context"
	"encoding/json"
)

// The optional desktop framework adapter uses the same native document caller
// as source SDK commands. It is not another user/plugin command or a way to
// deserialize a NativeFrame/Caller from a runtime request.
const frameworkRuntimeCommand = "framework_runtime_call"

type FrameworkRuntimeArgs struct {
	Object int             `json:"object"`
	Method int             `json:"method"`
	Args   json.RawMessage `json:"args"`
}

// FrameworkRuntimeService stays independent of Wails and Cocoa. The desktop
// implementation owns the actual processor/window binding and cancellation;
// no client-provided view/window/client/document identifiers are trusted here.
type FrameworkRuntimeService interface {
	InvokeFrameworkRuntime(context.Context, Caller, FrameworkRuntimeArgs) (any, error)
}

func (t *Transport) installFrameworkRuntime(service FrameworkRuntimeService) {
	if service == nil {
		return
	}
	t.handlers[frameworkRuntimeCommand] = func(ctx context.Context, caller Caller, raw json.RawMessage) (any, error) {
		var args FrameworkRuntimeArgs
		if err := decodeRequired(raw, &args, "object", "method"); err != nil {
			return nil, err
		}
		return service.InvokeFrameworkRuntime(ctx, caller, args)
	}
}
