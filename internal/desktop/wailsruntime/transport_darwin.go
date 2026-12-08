//go:build darwin && cgo

// Package wailsruntime carries selected framework bindings over Otto's existing
// native-frame transport. Public runtime assets are never native authority.
package wailsruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

type NativeBoundary interface {
	WithNativeCallerJoined(context.Context, bridge.Caller, func(nativebridge.NativeView) error) error
}

type Transport struct {
	mu                       sync.Mutex
	work                     sync.WaitGroup
	processor                *application.MessageProcessor
	ctx                      context.Context
	cancel                   context.CancelFunc
	boundary                 NativeBoundary
	view                     nativebridge.NativeView
	window                   *application.WebviewWindow
	guard                    uintptr
	started, closing, closed bool
	closeDone                chan struct{}
	closeErr                 error
}

func New() *Transport { return &Transport{closeDone: make(chan struct{})} }

func (t *Transport) Start(ctx context.Context, processor *application.MessageProcessor) error {
	if ctx == nil || processor == nil {
		return errors.New("framework transport requires its actual application context and message processor")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.started || t.closing || t.closed {
		return errors.New("framework transport has already started or retired")
	}
	t.ctx, t.cancel = context.WithCancel(ctx)
	t.processor, t.started = processor, true
	return nil
}

// BindPrimary runs from the real pre-navigation native-ready callback. Neither
// a client window label nor a page-supplied framework ID can select this owner.
func (t *Transport) BindPrimary(boundary NativeBoundary, view nativebridge.NativeView, window *application.WebviewWindow) error {
	if boundary == nil || view.Window == nil || view.WebView == nil || window == nil {
		return bridge.ErrUnauthorized
	}
	if window.ID() == 0 || window.ID() > math.MaxUint32 || window.NativeWindow() != view.Window {
		return bridge.ErrUnauthorized
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.started || t.closing || t.closed || t.boundary != nil {
		return bridge.ErrUnauthorized
	}
	guard := installExternalFence(view)
	if guard == 0 {
		return errors.New("framework native transport requires the original main-thread window and webview")
	}
	t.boundary, t.view, t.window, t.guard = boundary, view, window, guard
	return nil
}

// Close is an off-main operation. Even when its caller's deadline expires, the
// retained drain continues owning accepted work until the actual method returns.
// The application must retain this transport and its native owner on an error.
func (t *Transport) Close(ctx context.Context) error {
	if ctx == nil {
		return errors.New("framework close requires a context")
	}
	t.mu.Lock()
	if !t.closing {
		t.closing = true
		if t.cancel != nil {
			t.cancel()
		}
		go t.drain()
	}
	done := t.closeDone
	t.mu.Unlock()
	select {
	case <-done:
		t.mu.Lock()
		err := t.closeErr
		t.mu.Unlock()
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *Transport) drain() {
	t.work.Wait()
	t.mu.Lock()
	guard := t.guard
	t.mu.Unlock()
	var err error
	if guard != 0 {
		application.InvokeSync(func() {
			if !closeExternalFence(guard) {
				err = errors.New("framework native message fence did not retire")
			}
		})
	}
	t.mu.Lock()
	t.closeErr = err
	if err == nil {
		t.closed = true
		t.guard = 0
		t.boundary = nil
		t.window = nil
		t.view = nativebridge.NativeView{}
	}
	close(t.closeDone)
	t.mu.Unlock()
}

// Wails calls Stop on its native shutdown path: never wait for Go work or
// dispatch synchronously to AppKit here. The off-main application owner drains.
func (t *Transport) Stop() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed {
		return errors.New("framework transport must be closed and joined before native shutdown")
	}
	return t.closeErr
}

func (t *Transport) InvokeFrameworkRuntime(ctx context.Context, caller bridge.Caller, args bridge.FrameworkRuntimeArgs) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !caller.Valid() || caller.Label() != "main" || caller.WindowLabel() != "main" {
		return nil, bridge.ErrUnauthorized
	}
	t.mu.Lock()
	if !t.started || t.closing || t.closed || t.boundary == nil {
		t.mu.Unlock()
		return nil, bridge.ErrUnavailable
	}
	boundary, view, window, processor, ownerCtx := t.boundary, t.view, t.window, t.processor, t.ctx
	t.work.Add(1)
	t.mu.Unlock()
	defer t.work.Done()
	callCtx, cancel := context.WithCancel(caller.DocumentContext())
	stopOwner := context.AfterFunc(ownerCtx, cancel)
	stopRequest := context.AfterFunc(ctx, cancel)
	defer func() { stopOwner(); stopRequest(); cancel() }()
	if err := callCtx.Err(); err != nil {
		return nil, err
	}
	check := func(actual nativebridge.NativeView) error {
		if actual != view || window.NativeWindow() != actual.Window || !caller.Valid() {
			return bridge.ErrUnauthorized
		}
		return callCtx.Err()
	}
	if err := boundary.WithNativeCallerJoined(callCtx, caller, check); err != nil {
		return nil, err
	}
	var value any
	var err error
	if args.Object == nativeControlObject {
		message, decodeErr := nativeControlMessage(args)
		if decodeErr != nil {
			return nil, decodeErr
		}
		// Preserve the actual framework handler, but admit its native effect
		// only on the original window/view's current main-frame document.
		err = boundary.WithNativeCallerJoined(callCtx, caller, func(actual nativebridge.NativeView) error {
			if checkErr := check(actual); checkErr != nil {
				return checkErr
			}
			window.HandleMessage(message)
			return callCtx.Err()
		})
		value = map[string]any{}
	} else {
		request, buildErr := buildRuntimeRequest(uint32(window.ID()), caller, args)
		if buildErr != nil {
			return nil, buildErr
		}
		value, err = processor.HandleRuntimeCallWithIDs(callCtx, request)
	}
	// A bound method may ignore cancellation. The owner remains joined until it
	// returns, and its old result is not delivered into a replacement document.
	if contextErr := callCtx.Err(); contextErr != nil {
		return nil, contextErr
	}
	if checkErr := boundary.WithNativeCallerJoined(callCtx, caller, check); checkErr != nil {
		return nil, checkErr
	}
	if err != nil {
		var callError *application.CallError
		if errors.As(err, &callError) {
			return runtimeResponse{Error: callError}, nil
		}
		return nil, err
	}
	if value == nil {
		value = map[string]any{}
	}
	return runtimeResponse{Result: value}, nil
}

type runtimeResponse struct {
	Result any                    `json:"result,omitempty"`
	Error  *application.CallError `json:"error,omitempty"`
}

func buildRuntimeRequest(actualID uint32, caller bridge.Caller, args bridge.FrameworkRuntimeArgs) (*application.RuntimeRequest, error) {
	if actualID == 0 || !caller.Valid() || caller.Label() != "main" || caller.WindowLabel() != "main" || caller.DocumentContext().Err() != nil {
		return nil, bridge.ErrUnauthorized
	}
	if args.Method != 0 || (args.Object != 0 && args.Object != 10) {
		return nil, bridge.ErrUnauthorized
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(args.Args, &raw); err != nil || raw == nil {
		return nil, errors.New("framework request requires object arguments")
	}
	var id string
	if err := json.Unmarshal(raw["call-id"], &id); err != nil || id == "" || len(id) > 256 {
		return nil, errors.New("framework request requires a bounded call-id")
	}
	target := caller.NativeTarget()
	qualified, _ := json.Marshal(fmt.Sprintf("otto:%d:%d:%s", target.ViewID, target.Generation, id))
	projected := map[string]json.RawMessage{"call-id": qualified}
	if args.Object == 0 {
		for _, key := range []string{"methodName", "methodID", "args"} {
			if value, ok := raw[key]; ok {
				projected[key] = value
			}
		}
	}
	body, err := json.Marshal(projected)
	if err != nil {
		return nil, err
	}
	requestArgs := &application.Args{}
	if err := json.Unmarshal(body, requestArgs); err != nil {
		return nil, err
	}
	return &application.RuntimeRequest{Object: args.Object, Method: args.Method, Args: requestArgs, WebviewWindowID: actualID, NativeOwnedContext: true}, nil
}

func forbiddenFrameworkHTTP(path string) bool {
	return path == "/wails/runtime" || strings.HasPrefix(path, "/wails/stream/") || strings.HasPrefix(path, "/wails/eventpayload/")
}

func (t *Transport) Handler() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if forbiddenFrameworkHTTP(r.URL.Path) {
				http.Error(w, "native framework authority required", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// Middleware must be the outermost Assets.Middleware because the framework's
// stream and parked-event paths precede its optional Transport.Handler.
func (t *Transport) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if forbiddenFrameworkHTTP(r.URL.Path) {
			http.Error(w, "native framework authority required", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/wails/runtime.js" || r.URL.Path == "/wails/otto-runtime-core.js" {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			if r.URL.Path == "/wails/runtime.js" {
				w.Header().Set("Content-Type", "application/javascript")
				w.Header().Set("Cache-Control", "no-store")
				if r.Method != http.MethodHead {
					_, _ = w.Write([]byte(runtimeModule))
				}
				return
			}
			copyRequest := r.Clone(r.Context())
			copyURL := *r.URL
			copyURL.Path = "/wails/runtime.js"
			copyURL.RawPath = ""
			copyURL.RawQuery = ""
			copyRequest.URL = &copyURL
			next.ServeHTTP(w, copyRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

const runtimeModule = `import {setTransport} from '/wails/otto-runtime-core.js';
import transport from '/wails/transport.js';
setTransport(transport);
// The original module initializes before its consumer can select a transport.
// Its raw ready message is inert; announce readiness only after native admission.
void transport.invoke('wails:runtime:ready').catch(error=>console.error('Native framework initialization failed',error));
export * from '/wails/otto-runtime-core.js';
`

func (t *Transport) JSClient() []byte { return []byte(nativeClient) }

const nativeClient = `import {Call} from '/wails/otto-runtime-core.js';
const transport={async call(object,method,_window,args){
 const native=window.__OTTO_NATIVE__;
 if(!native)throw new Error('Native framework transport is unavailable');
 await native.ready();
 const response=await native.invoke('framework_runtime_call',{object,method,args});
 if(response&&response.error){const wire=response.error;let error;
  if(wire.kind==='ReferenceError')error=new ReferenceError(wire.message);
  else if(wire.kind==='TypeError')error=new TypeError(wire.message);
  else if(wire.kind==='RuntimeError')error=new Call.RuntimeError(wire.message);
  else error=new Error(wire.message);error.cause=wire.cause;throw error;}
 return response&&response.result;
},invoke(message){return transport.call(-1,0,'',{message});}};
export default transport;
`
