//go:build darwin && cgo

package wailsruntime

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/wailsapp/wails/v3/pkg/application"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"strings"
	"testing"
)

var _ application.Transport = New()
var _ application.TransportHTTPHandler = New()

func TestFrameworkHTTPAuthorityIsNotAStaticAssetAlias(t *testing.T) {
	tr := New()
	calls := 0
	seen := ""
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		seen = r.URL.Path
		w.Header().Set("Content-Type", "application/javascript")
		io.WriteString(w, "export const original='real-upstream-asset';")
	})
	for _, method := range []string{"GET", "POST", "HEAD"} {
		for _, path := range []string{"/wails/runtime", "/wails/runtime?object=0&method=0", "/wails/%72untime?object=0"} {
			for _, h := range []http.Handler{tr.Middleware(next), tr.Handler()(next)} {
				before := calls
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
				if rec.Code != http.StatusForbidden || calls != before {
					t.Fatalf("raw %s %s reached framework (%d)", method, path, rec.Code)
				}
			}
		}
	}
	rec := httptest.NewRecorder()
	tr.Middleware(next).ServeHTTP(rec, httptest.NewRequest("GET", "/wails/runtime.js", nil))
	if !strings.Contains(rec.Body.String(), "setTransport") || !strings.Contains(rec.Body.String(), "/wails/otto-runtime-core.js") || !strings.Contains(rec.Body.String(), "export *") {
		t.Fatal("official v3 exports/native transport not installed")
	}
	rec = httptest.NewRecorder()
	tr.Middleware(next).ServeHTTP(rec, httptest.NewRequest("GET", "/wails/otto-runtime-core.js?object=0", nil))
	if seen != "/wails/runtime.js" || rec.Body.String() != "export const original='real-upstream-asset';" {
		t.Fatal("core alias changed upstream bytes or became raw RPC")
	}
	rec = httptest.NewRecorder()
	before := calls
	tr.Middleware(next).ServeHTTP(rec, httptest.NewRequest("POST", "/wails/otto-runtime-core.js", nil))
	if rec.Code != http.StatusMethodNotAllowed || calls != before {
		t.Fatal("core alias accepted non-asset request")
	}
	rec = httptest.NewRecorder()
	tr.Middleware(next).ServeHTTP(rec, httptest.NewRequest("GET", "/assets/original.js", nil))
	if seen != "/assets/original.js" || rec.Body.String() != "export const original='real-upstream-asset';" {
		t.Fatal("normal assets were replaced")
	}
}

type callerCapture struct {
	bridge.PaneService
	caller bridge.Caller
}

func (c *callerCapture) PaneState(_ context.Context, caller bridge.Caller) (*bridge.PaneState, error) {
	c.caller = caller
	return nil, nil
}
func currentCaller(t *testing.T, tr *bridge.Transport, capture *callerCapture, id uint64) (bridge.Caller, uint64) {
	t.Helper()
	generation, err := tr.AttachView(id, bridge.View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = tr.Dispatch(context.Background(), bridge.NativeFrame{ViewID: id, Generation: generation, MainFrame: true, Origin: "wails://wails", URL: "wails://wails/index.html"}, bridge.Request{Command: "pane_state"})
	if err != nil {
		t.Fatal(err)
	}
	return capture.caller, generation
}
func TestFrameworkRequestUsesActualOwnerAndGenerationForCallAndCancel(t *testing.T) {
	capture := &callerCapture{}
	tr := bridge.NewTransport(bridge.Services{Panes: capture})
	caller, generation := currentCaller(t, tr, capture, 7)
	var wire bridge.FrameworkRuntimeArgs
	if err := json.Unmarshal([]byte(`{"object":0,"method":0,"args":{"call-id":"same-client-id","methodName":"main.Counter.Tick","args":[],"webviewWindowId":999,"clientId":"fake"},"windowName":"other","clientId":"fake","generation":999,"webviewWindowId":999}`), &wire); err != nil {
		t.Fatal(err)
	}
	request, err := buildRuntimeRequest(41, caller, wire)
	if err != nil {
		t.Fatal(err)
	}
	if request.WebviewWindowID != 41 || request.WebviewWindowName != "" || request.ClientID != "" || !request.NativeOwnedContext {
		t.Fatalf("client chose framework context: %+v", request)
	}
	callID := request.Args.AsMap().String("call-id")
	if callID == nil || *callID == "same-client-id" {
		t.Fatal("call ID lacks actual document namespace")
	}
	cancel, err := buildRuntimeRequest(41, caller, bridge.FrameworkRuntimeArgs{Object: 10, Method: 0, Args: json.RawMessage(`{"call-id":"same-client-id"}`)})
	if err != nil {
		t.Fatal(err)
	}
	cancelID := cancel.Args.AsMap().String("call-id")
	if cancelID == nil || *cancelID != *callID {
		t.Fatal("explicit cancel did not use same actual document namespace")
	}
	tr.DetachView(7, generation)
	if _, err := buildRuntimeRequest(41, caller, wire); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatal("old document built a framework request")
	}
	next, _ := currentCaller(t, tr, capture, 7)
	newRequest, err := buildRuntimeRequest(41, next, wire)
	if err != nil {
		t.Fatal(err)
	}
	newID := newRequest.Args.AsMap().String("call-id")
	if newID == nil || *newID == *callID {
		t.Fatal("new document can cancel prior generation")
	}
}
func TestFrameworkPolicyDoesNotGrantUnrequestedNativeBuiltins(t *testing.T) {
	capture := &callerCapture{}
	tr := bridge.NewTransport(bridge.Services{Panes: capture})
	caller, _ := currentCaller(t, tr, capture, 1)
	for _, object := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 11, 12} {
		if _, err := buildRuntimeRequest(41, caller, bridge.FrameworkRuntimeArgs{Object: object, Method: 0, Args: json.RawMessage(`{}`)}); !errors.Is(err, bridge.ErrUnauthorized) {
			t.Fatalf("implicit framework object%d gained source capability: %v", object, err)
		}
	}
}
func TestFrameworkTransportHasExplicitOffMainOwnerRetirement(t *testing.T) {
	tr := New()
	if err := tr.Stop(); err == nil {
		t.Fatal("framework OnShutdown silently skipped owned drain")
	}
	if err := tr.Start(context.Background(), nil); err == nil {
		t.Fatal("nil actual MessageProcessor admitted")
	}
	processor := application.NewMessageProcessor(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := tr.Start(context.Background(), processor); err != nil {
		t.Fatal(err)
	}
	if err := tr.BindPrimary(nil, nativebridge.NativeView{}, nil); err == nil {
		t.Fatal("unselected original native primary admitted")
	}
	if err := tr.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := tr.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := tr.Start(context.Background(), processor); err == nil {
		t.Fatal("closed owner restarted")
	}
}
func TestFrameworkClientHasNoSecretOrGlobalFetchPatch(t *testing.T) {
	client := string(New().JSClient())
	for _, required := range []string{"framework_runtime_call", "__OTTO_NATIVE__", "ready", "invoke"} {
		if !strings.Contains(client, required) {
			t.Fatalf("actual native client missing %s", required)
		}
	}
	for _, forbidden := range []string{"window.fetch =", "window.fetch=", "globalThis.fetch=", "document.cookie", "localStorage", "sessionStorage", "XMLHttpRequest"} {
		if strings.Contains(client, forbidden) {
			t.Fatalf("client introduced ambient authority: %s", forbidden)
		}
	}
}
