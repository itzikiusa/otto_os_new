package browser

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/bridge"
	"strings"
	"testing"
	"time"
)

type recordingNative struct {
	exists         map[string]bool
	commands       []Command
	has            int
	pending        PendingEval
	evals, cancels int
}

func (n *recordingNative) Has(_ context.Context, _ bridge.Caller, id string) (bool, error) {
	n.has++
	return n.exists[id], nil
}
func (n *recordingNative) Execute(_ context.Context, _ bridge.Caller, c Command) error {
	n.commands = append(n.commands, c)
	if c.Operation == Open {
		if n.exists == nil {
			n.exists = map[string]bool{}
		}
		n.exists[c.ID] = true
	}
	return nil
}
func (n *recordingNative) Evaluate(_ context.Context, _ bridge.Caller, id, js string) (PendingEval, error) {
	n.evals++
	p := n.pending
	p.Cancel = func() { n.cancels++ }
	return p, nil
}
func transport(t *testing.T, n Native) (*bridge.Transport, bridge.NativeFrame) {
	t.Helper()
	tr := bridge.NewTransport(bridge.Services{Browser: New(n)})
	g, err := tr.AttachView(1, bridge.View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	return tr, bridge.NativeFrame{ViewID: 1, Generation: g, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}
}
func invoke(t *testing.T, tr *bridge.Transport, f bridge.NativeFrame, name, args string) (string, error) {
	t.Helper()
	b, err := tr.Dispatch(context.Background(), f, bridge.Request{Command: name, Args: json.RawMessage(args)})
	return string(b), err
}
func TestSourceURLsCanonicalizationSchemeAndErrors(t *testing.T) {
	for _, raw := range []string{"https://example.com/", "http://127.0.0.1:3000/x", "about:blank"} {
		if _, err := ParseURL(raw); err != nil {
			t.Fatal(raw, err)
		}
	}
	for _, raw := range []string{"file:///etc/passwd", "tauri://localhost/", "asset://localhost/x", "javascript:alert(1)", "data:text/html,<b>x</b>", "about:srcdoc", "otto://browser-new-tab", "vscode://file/x"} {
		if _, err := ParseURL(raw); err == nil {
			t.Fatal(raw)
		}
	}
	for raw, want := range map[string]string{"relative": "bad url 'relative': relative URL without a base", "http://": "bad url 'http://': empty host", "http://example.com:99999": "bad url 'http://example.com:99999': invalid port number"} {
		if _, err := ParseURL(raw); err == nil || err.Error() != want {
			t.Fatal(raw, err)
		}
	}
	if got, err := ParseURL("HTTP://EXAMPLE.COM:80/a/../b"); err != nil || got != "http://example.com/b" {
		t.Fatal(got, err)
	}
}
func TestSourceOpenGeometryGlobalIDAndNavigateMissingOrdering(t *testing.T) {
	n := &recordingNative{}
	tr, f := transport(t, n)
	if _, err := invoke(t, tr, f, "browser_navigate", `{"id":"missing","url":"javascript:bad"}`); err != nil || len(n.commands) != 0 {
		t.Fatal(err, n.commands)
	}
	if _, err := invoke(t, tr, f, "browser_open", `{"id":"tab","url":"http://localhost:3000","x":-10,"y":-20,"width":0,"height":-5}`); err != nil {
		t.Fatal(err)
	}
	got := n.commands[0]
	if got.Operation != Open || got.URL != "http://localhost:3000/" || got.Rect.X != -10 || got.Rect.Y != -20 || got.Rect.Width != 1 || got.Rect.Height != 1 {
		t.Fatal(got)
	}
	if _, err := invoke(t, tr, f, "browser_navigate", `{"id":"tab","url":"javascript:bad"}`); err == nil || !strings.Contains(err.Error(), "unsupported url scheme 'javascript:'") {
		t.Fatal(err)
	}
	for _, label := range []string{"w2", "popout-1", "otto-bar", "otto-tray", "host-room-1", "otto-pane-main"} {
		g, err := tr.AttachView(2, bridge.View{Label: label, Origin: f.Origin})
		if err != nil {
			t.Fatal(err)
		}
		other := f
		other.ViewID = 2
		other.Generation = g
		if _, err = invoke(t, tr, other, "browser_open", `{"id":"tab","url":"about:blank","x":0,"y":0,"width":50,"height":60}`); err != nil {
			t.Fatal(label, err)
		}
		tr.DetachView(2, g)
	}
	if len(n.exists) != 1 {
		t.Fatal("per-window namespace changed global source id", n.exists)
	}
}
func TestAllSourceMissingOperationsAndBulkStillDispatchToActualOwner(t *testing.T) {
	n := &recordingNative{}
	tr, f := transport(t, n)
	for _, op := range []string{"browser_bounds", "browser_reload", "browser_show", "browser_hide", "browser_close", "browser_devtools"} {
		args := `{"id":"missing"}`
		if op == "browser_bounds" {
			args = `{"id":"missing","x":0,"y":0,"width":0,"height":0}`
		}
		if _, err := invoke(t, tr, f, op, args); err != nil {
			t.Fatal(op, err)
		}
	}
	if len(n.commands) != 0 {
		t.Fatal(n.commands)
	}
	for _, op := range []string{"browser_hide_all", "browser_close_all"} {
		if _, err := invoke(t, tr, f, op, `{}`); err != nil {
			t.Fatal(op, err)
		}
	}
	if len(n.commands) != 2 || n.commands[0].Operation != HideAll || n.commands[1].Operation != CloseAll {
		t.Fatal(n.commands)
	}
	if _, err := invoke(t, tr, f, "browser_eval", `{"id":"missing","js":"1"}`); err == nil || err.Error() != "no live webview for tab missing" {
		t.Fatal(err)
	}
}
func TestEvalSourceValueDropTimeoutAndCancellation(t *testing.T) {
	for _, which := range []string{"value", "drop", "timeout"} {
		t.Run(which, func(t *testing.T) {
			ch := make(chan EvalResult, 1)
			if which == "value" {
				ch <- EvalResult{Value: `"ok"`}
			}
			if which == "drop" {
				close(ch)
			}
			n := &recordingNative{exists: map[string]bool{"tab": true}, pending: PendingEval{Result: ch}}
			s := New(n)
			s.evalTimeout = 20 * time.Millisecond
			tr := bridge.NewTransport(bridge.Services{Browser: s})
			g, _ := tr.AttachView(1, bridge.View{Label: "main", Origin: "wails://wails"})
			f := bridge.NativeFrame{ViewID: 1, Generation: g, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}
			raw, err := invoke(t, tr, f, "browser_eval", `{"id":"tab","js":"1"}`)
			switch which {
			case "value":
				if err != nil || raw != `"\"ok\""` {
					t.Fatal(raw, err)
				}
			case "drop":
				if err == nil || err.Error() != "eval callback never fired" {
					t.Fatal(err)
				}
			case "timeout":
				if err == nil || err.Error() != "eval timed out after 20 ms" {
					t.Fatal(err)
				}
			}
			if n.cancels != 1 {
				t.Fatal("pending completion lease leaked", n.cancels)
			}
		})
	}
	if EvalTimeout != 5*time.Second {
		t.Fatal(EvalTimeout)
	}
}
func TestCanceledRemoteSubframeAndStaleCallerHaveNoEffect(t *testing.T) {
	n := &recordingNative{}
	tr, f := transport(t, n)
	for _, kind := range []string{"remote", "subframe", "stale"} {
		bad := f
		switch kind {
		case "remote":
			bad.URL = "https://example.com"
		case "subframe":
			bad.MainFrame = false
		case "stale":
			bad.Generation++
		}
		if _, err := invoke(t, tr, bad, "browser_hide_all", `{}`); !errors.Is(err, bridge.ErrUnauthorized) {
			t.Fatal(kind, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := tr.Dispatch(ctx, f, bridge.Request{Command: "browser_hide_all", Args: json.RawMessage(`{}`)})
	if !errors.Is(err, context.Canceled) || len(n.commands) != 0 {
		t.Fatal(err, n.commands)
	}
}

func TestBrowserClearDataDispatchesEmptyIDAndEnforcesCallerAuth(t *testing.T) {
	n := &recordingNative{}
	tr, f := transport(t, n)

	if _, err := invoke(t, tr, f, "browser_clear_data", `{}`); err != nil {
		t.Fatalf("browser_clear_data authorized caller failed: %v", err)
	}
	if len(n.commands) != 1 || n.commands[0].Operation != ClearData || n.commands[0].ID != "" {
		t.Fatalf("unexpected command recorded: %+v", n.commands)
	}

	// Remote/subframe/stale callers must be rejected fail-closed without executing ClearData.
	for _, kind := range []string{"remote", "subframe", "stale"} {
		bad := f
		switch kind {
		case "remote":
			bad.URL = "https://example.com"
		case "subframe":
			bad.MainFrame = false
		case "stale":
			bad.Generation++
		}
		if _, err := invoke(t, tr, bad, "browser_clear_data", `{}`); !errors.Is(err, bridge.ErrUnauthorized) {
			t.Fatalf("browser_clear_data %s caller = %v, want ErrUnauthorized", kind, err)
		}
	}
	if len(n.commands) != 1 {
		t.Fatalf("unauthorized browser_clear_data executed native commands: %+v", n.commands)
	}
}
