package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"otto/internal/serdejson"
	"reflect"
	"strings"
	"sync"
)

var (
	ErrUnauthorized   = errors.New("native caller is not authorized")
	ErrUnavailable    = errors.New("native command is not implemented or its service is unavailable")
	ErrArguments      = errors.New("invalid native command arguments")
	ErrUnknownCommand = errors.New("unknown native command")
)

type Request struct {
	Command string          `json:"command"`
	Args    json.RawMessage `json:"args"`
}

// NativeFrame is trusted input from WKScriptMessage.webView/frameInfo, never
// deserialized from a page. ViewID is a host-assigned token, not a JS window ID.
type NativeFrame struct {
	ViewID     uint64
	Generation uint64
	MainFrame  bool
	URL        string
	Origin     string
}
type View struct {
	Label       string
	Origin      string
	WindowLabel string
}
type viewRecord struct {
	View
	generation     uint64
	document       context.Context
	cancelDocument context.CancelFunc
}
type Caller struct {
	label       string
	windowLabel string
	frame       NativeFrame
	transport   *Transport
}

func (c Caller) Label() string       { return c.label }
func (c Caller) WindowLabel() string { return c.windowLabel }
func (c Caller) URL() string         { return c.frame.URL }
func (c Caller) Generation() uint64  { return c.frame.Generation }

// SameNativeDocument compares sealed Go-owned identity, never labels or JSON.
func (c Caller) SameNativeDocument(other Caller) bool {
	return c.transport != nil && c.transport == other.transport &&
		c.frame.ViewID == other.frame.ViewID && c.frame.Generation == other.frame.Generation
}

// Valid must be checked on the native main queue before an asynchronous native
// side effect. Dispatch also checks again before returning a completed response.
func (c Caller) Valid() bool {
	if c.transport == nil {
		return false
	}
	_, err := c.transport.caller(c.frame)
	return err == nil
}

type handler func(context.Context, Caller, json.RawMessage) (any, error)
type Transport struct {
	mu       sync.RWMutex
	next     uint64
	views    map[uint64]viewRecord
	handlers map[string]handler
}

func NewTransport(services Services) *Transport {
	t := &Transport{views: map[uint64]viewRecord{}, handlers: map[string]handler{}}
	t.install(services)
	t.installBuiltins(services.Builtins, services.BackgroundState)
	presentations := services.BrowserPresentations
	if presentations == nil {
		presentations, _ = services.Browser.(BrowserPresentationService)
	}
	t.installBrowserPresentations(presentations)
	t.installContinuity(services.Continuity)
	t.installFrameworkRuntime(services.FrameworkRuntime)
	return t
}

// AttachView is called by native lifecycle code after successful creation.
// The exact local origin is captured by the native host's asset configuration;
// arbitrary HTTP(S) origins and remote invitation/browser views cannot register.
func (t *Transport) AttachView(id uint64, view View) (uint64, error) {
	if id == 0 || !privilegedLabel(view.Label) || !assetOrigin(view.Origin) {
		return 0, ErrUnauthorized
	}
	if view.WindowLabel == "" {
		view.WindowLabel = view.Label
	}
	view.Origin = strings.TrimSuffix(view.Origin, "/")
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.views[id]; exists {
		return 0, fmt.Errorf("native view is already attached")
	}
	for _, record := range t.views {
		if record.Label == view.Label {
			return 0, fmt.Errorf("native view label is already attached")
		}
	}
	t.next++
	if t.next == 0 {
		panic("native view generation exhausted")
	}
	document, cancelDocument := context.WithCancel(context.Background())
	t.views[id] = viewRecord{View: view, generation: t.next, document: document, cancelDocument: cancelDocument}
	return t.next, nil
}
func (t *Transport) DetachView(id, generation uint64) {
	t.mu.Lock()
	record, ok := t.views[id]
	retired := ok && record.generation == generation
	if retired {
		delete(t.views, id)
	}
	t.mu.Unlock()
	// Cancellation follows native-generation revocation. Never run a cancellation
	// tree while holding the transport registry lock.
	if retired && record.cancelDocument != nil {
		record.cancelDocument()
	}
}

// ReparentView is called only after a successful AppKit move of the existing
// WKWebView. Preserve generation and document identity; update the source's
// injected Window parameter separately from its invoking Webview label.
func (t *Transport) ReparentView(id, generation uint64, windowLabel string) error {
	if windowLabel == "" {
		return ErrUnauthorized
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	record, ok := t.views[id]
	if !ok || record.generation != generation {
		return ErrUnauthorized
	}
	record.WindowLabel = windowLabel
	t.views[id] = record
	return nil
}
func assetOrigin(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Path == "" || u.Path == "/") && u.Port() == "" && ((u.Scheme == "wails" && u.Host == "wails") || (u.Scheme == "otto" && u.Host == "app"))
}
func numbered(label, prefix string) bool {
	n, ok := strings.CutPrefix(label, prefix)
	if !ok || n == "" {
		return false
	}
	for _, r := range n {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
func privilegedLabel(label string) bool {
	return label == "main" || numbered(label, "w") || numbered(label, "popout-") || label == "otto-bar" || label == "otto-tray" || numbered(label, "host-room-") || label == "otto-pane-main" || (strings.HasPrefix(label, "otto-pane-") && numbered(strings.TrimPrefix(label, "otto-pane-"), "w"))
}
func (t *Transport) caller(frame NativeFrame) (Caller, error) {
	if !frame.MainFrame {
		return Caller{}, ErrUnauthorized
	}
	t.mu.RLock()
	record, ok := t.views[frame.ViewID]
	t.mu.RUnlock()
	if !ok || record.generation != frame.Generation || record.Origin != frame.Origin {
		return Caller{}, ErrUnauthorized
	}
	u, err := url.Parse(frame.URL)
	if err != nil || u.User != nil || u.Opaque != "" || u.Scheme+"://"+u.Host != record.Origin {
		return Caller{}, ErrUnauthorized
	}
	return Caller{label: record.Label, windowLabel: record.WindowLabel, frame: frame, transport: t}, nil
}
func (t *Transport) Dispatch(ctx context.Context, frame NativeFrame, request Request) (json.RawMessage, error) {
	caller, err := t.caller(frame)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if request.Command == frameworkRuntimeCommand {
		// Framework APIs must never turn a local secondary/room/tray into an
		// owner of the application's primary Wails window or Go services.
		if caller.Label() != "main" || caller.WindowLabel() != "main" {
			return nil, ErrUnauthorized
		}
	} else if _, ok := commandByName[request.Command]; !ok {
		if _, builtin := builtinByName[request.Command]; !builtin {
			return nil, ErrUnknownCommand
		}
	}
	invoke, ok := t.handlers[request.Command]
	if !ok {
		return nil, ErrUnavailable
	}
	value, err := invoke(ctx, caller, request.Args)
	if err != nil {
		return nil, err
	}
	if !caller.Valid() {
		return nil, ErrUnauthorized
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

func decodeRequired(raw json.RawMessage, target any, required ...string) error {
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage(`{}`)
	}
	// InvokeBody::Json is captured as a whole serde_json::Value before Tauri
	// looks up any argument. Even ignored or overwritten members must satisfy
	// its Unicode, number and recursion rules. Keep raw recognized payloads
	// intact after validation, including opaque message Values.
	if _, err := serdejson.ParseValue(raw); err != nil {
		return fmt.Errorf("%w: %v", ErrArguments, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		// Value::get(key) on a scalar, array or null yields None. Commands
		// with no required JS arguments therefore retain their defaults;
		// required arguments still fail at the exact-key lookup below.
		fields = make(map[string]json.RawMessage)
	}
	for _, field := range required {
		value, ok := fields[field]
		if !ok || (field != "message" && string(value) == "null") {
			return fmt.Errorf("%w: missing field %s", ErrArguments, field)
		}
	}
	// Tauri looks up each command argument by its exact source key. Re-decoding
	// the original object would let encoding/json's case folding reinterpret an
	// unrelated key (Route, Token, SnipId) as an argument or nested credential.
	// Project just this typed argument object. Nested custom UnmarshalJSON rules
	// still run, and opaque RawMessage/map payloads retain all of their own keys.
	selected := raw
	typ := reflect.TypeOf(target)
	for typ != nil && typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ != nil && typ.Kind() == reflect.Struct {
		known := make(map[string]json.RawMessage, typ.NumField())
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			if field.PkgPath != "" {
				continue
			}
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			if name == "" {
				name = field.Name
			}
			if value, ok := fields[name]; ok {
				known[name] = value
			}
		}
		var err error
		selected, err = json.Marshal(known)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrArguments, err)
		}
	}
	if err := json.Unmarshal(selected, target); err != nil {
		return fmt.Errorf("%w: %v", ErrArguments, err)
	}
	return nil
}
func typed[A any, R any](t *Transport, name string, call func(context.Context, Caller, A) (R, error)) {
	t.handlers[name] = func(ctx context.Context, caller Caller, raw json.RawMessage) (any, error) {
		var args A
		if err := decodeRequired(raw, &args, commandByName[name].required...); err != nil {
			return nil, err
		}
		return call(ctx, caller, args)
	}
}
func unit[A any](t *Transport, name string, call func(context.Context, Caller, A) error) {
	typed(t, name, func(ctx context.Context, c Caller, a A) (any, error) { return nil, call(ctx, c, a) })
}
func nonnil[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}
