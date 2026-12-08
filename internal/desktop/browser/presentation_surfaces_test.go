package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

// These fixtures model only native scope inventory/effects and original ACK
// gates. Revisions, epochs, sequences, retry journals and ownership decisions
// belong exclusively to the actual Service/Backend under Transport.Dispatch.
type surfaceGate struct {
	entered     chan struct{}
	release     chan struct{}
	enteredOnce sync.Once
	releaseOnce sync.Once
}

func newSurfaceGate() *surfaceGate {
	return &surfaceGate{entered: make(chan struct{}), release: make(chan struct{})}
}
func (g *surfaceGate) hold() { g.enteredOnce.Do(func() { close(g.entered) }); <-g.release }
func (g *surfaceGate) open() { g.releaseOnce.Do(func() { close(g.release) }) }

type surfaceResolver struct {
	owner    *bridge.Transport
	platform *surfacePlatform
	mu       sync.Mutex
	ackGate  *surfaceGate
	ordinary atomic.Int32
}

func (r *surfaceResolver) WithNativeCaller(ctx context.Context, c bridge.Caller, fn func(nativebridge.NativeView) error) error {
	r.ordinary.Add(1)
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.owner == nil || !r.owner.OwnsCaller(c) {
		return bridge.ErrUnauthorized
	}
	return fn(nativebridge.NativeView{})
}
func (r *surfaceResolver) WithNativeCallerJoined(ctx context.Context, c bridge.Caller, fn func(nativebridge.NativeView) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.owner == nil || !r.owner.OwnsCaller(c) {
		return bridge.ErrUnauthorized
	}
	before := r.platform.commandEntries.Load()
	err := fn(nativebridge.NativeView{})
	if r.platform.commandEntries.Load() > before {
		r.mu.Lock()
		gate := r.ackGate
		r.ackGate = nil
		r.mu.Unlock()
		if gate != nil {
			gate.hold()
		}
	}
	return err
}

type surfaceEvents struct{}

func (surfaceEvents) BrowserURL(context.Context, string, string, string) error { return nil }
func (surfaceEvents) BrowserNewTab(context.Context, string, string) error      { return nil }

type surfaceScope struct {
	document bridge.EventTarget
	lifetime string
}
type surfaceTab struct {
	ID      string `json:"id"`
	URL     string `json:"url"`
	Visible bool   `json:"visible"`
	Rect    Rect   `json:"rect"`
	object  int
	form    string
}
type surfaceEffect struct {
	scope     surfaceScope
	operation string
	id        string
}
type surfacePlatform struct {
	original       nativePlatform
	mu             sync.Mutex
	tabs           map[surfaceScope]map[string]*surfaceTab
	legacy         map[string]bool
	effects        []surfaceEffect
	objects        int
	commandEntries atomic.Int32
	evalCancels    atomic.Int32
	beforeCommand  func(func() error)
	afterCommand   func(func() error)
	latestGuard    func() error
	failHide       bool
	evalEntered    chan struct{}
	evalOnce       sync.Once
	pendingCancels []func()
}

func (p *surfacePlatform) execute(_ context.Context, _ nativebridge.NativeView, _ string, command Command) (json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if command.Operation == Operation("has") {
		return json.Marshal(p.legacy[command.ID])
	}
	if command.Operation == Open {
		p.legacy[command.ID] = true
	}
	p.effects = append(p.effects, surfaceEffect{operation: "legacy-" + string(command.Operation), id: command.ID})
	return json.RawMessage(`null`), nil
}
func (*surfacePlatform) evaluate(context.Context, nativebridge.NativeView, string, string, string) (PendingEval, error) {
	return PendingEval{}, errors.New("unexpected ordinary eval fallback")
}
func (*surfacePlatform) observe(context.Context, nativebridge.NativeView, string, string, func(nativebridge.NativeView) error) error {
	return errors.New("unexpected ordinary observation fallback")
}
func (p *surfacePlatform) close(ctx context.Context) error {
	p.cancelEvals()
	return p.original.close(ctx)
}
func (p *surfacePlatform) cancelEvals() {
	p.mu.Lock()
	callbacks := append([]func(){}, p.pendingCancels...)
	p.mu.Unlock()
	for _, cancel := range callbacks {
		cancel()
	}
}
func (p *surfacePlatform) surfaceCommand(_ context.Context, _ nativebridge.NativeView, document bridge.EventTarget, lifetime, epoch string, command Command, guard func() error) (json.RawMessage, error) {
	p.commandEntries.Add(1)
	p.mu.Lock()
	p.latestGuard = guard
	before, after := p.beforeCommand, p.afterCommand
	p.mu.Unlock()
	if before != nil {
		before(guard)
	}
	if err := guard(); err != nil {
		return nil, err
	}
	scope := surfaceScope{document, lifetime}
	p.mu.Lock()
	tabs := p.tabs[scope]
	if tabs == nil {
		tabs = map[string]*surfaceTab{}
		p.tabs[scope] = tabs
	}
	tab := tabs[command.ID]
	switch command.Operation {
	case Open:
		if tab == nil {
			p.objects++
			tab = &surfaceTab{ID: command.ID, object: p.objects}
			tabs[command.ID] = tab
		}
		tab.URL = command.URL
		tab.Rect = command.Rect
		tab.Visible = true
	case Navigate:
		if tab != nil {
			tab.URL = command.URL
		}
	case Bounds:
		if tab != nil {
			tab.Rect = command.Rect
		}
	case Show:
		if tab != nil {
			tab.Visible = true
		}
	case Hide:
		if tab != nil {
			tab.Visible = false
		}
	case CloseTab:
		delete(tabs, command.ID)
	case Reload, Devtools:
	default:
		p.mu.Unlock()
		return nil, errors.New("unsupported fake managed operation")
	}
	p.effects = append(p.effects, surfaceEffect{scope, string(command.Operation), command.ID})
	p.mu.Unlock()
	if after != nil {
		after(guard)
	}
	if err := guard(); err != nil {
		return nil, err
	}
	return json.RawMessage(`null`), nil
}
func (p *surfacePlatform) surfaceTransition(_ context.Context, _ nativebridge.NativeView, document bridge.EventTarget, lifetime, revision, desired, epoch, selected string, rect *Rect, guard func() error, activationGuard func() error) (json.RawMessage, error) {
	if err := guard(); err != nil {
		return nil, err
	}
	scope := surfaceScope{document, lifetime}
	p.mu.Lock()
	defer p.mu.Unlock()
	tabs := p.tabs[scope]
	switch desired {
	case "parked":
		if !p.failHide {
			for _, tab := range tabs {
				tab.Visible = false
			}
		}
	case "resumed":
		for _, tab := range tabs {
			tab.Visible = false
		}
		if selected != "" {
			tab := tabs[selected]
			if tab == nil {
				return nil, errors.New("selected retained tab missing")
			}
			if rect == nil {
				return nil, errors.New("retained tab requires measured rect")
			}
			tab.Rect = *rect
			tab.Visible = true
		}
	case "retired":
		delete(p.tabs, scope)
		tabs = nil
	default:
		return nil, errors.New("unsupported fake transition")
	}
	p.effects = append(p.effects, surfaceEffect{scope, "transition-" + desired, selected})
	rows := make([]surfaceTab, 0, len(tabs))
	for _, tab := range tabs {
		rows = append(rows, *tab)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return json.Marshal(struct {
		Tabs []surfaceTab `json:"tabs"`
	}{rows})
}
func (p *surfacePlatform) surfaceEvaluate(_ context.Context, _ nativebridge.NativeView, _ bridge.EventTarget, _, _, _, _ string, guard func() error) (PendingEval, error) {
	if err := guard(); err != nil {
		return PendingEval{}, err
	}
	p.commandEntries.Add(1)
	result := make(chan EvalResult, 1)
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			p.evalCancels.Add(1)
			result <- EvalResult{Err: errors.New("eval callback never fired")}
			close(result)
		})
	}
	p.mu.Lock()
	p.pendingCancels = append(p.pendingCancels, cancel)
	p.mu.Unlock()
	p.evalOnce.Do(func() { close(p.evalEntered) })
	return PendingEval{Result: result, Cancel: cancel}, nil
}
func (p *surfacePlatform) copyTab(scope surfaceScope, id string) (surfaceTab, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	tab := p.tabs[scope][id]
	if tab == nil {
		return surfaceTab{}, false
	}
	return *tab, true
}
func (p *surfacePlatform) count(operation string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	count := 0
	for _, effect := range p.effects {
		if effect.operation == operation {
			count++
		}
	}
	return count
}

// An ordinary-only platform intentionally has no managed methods. Legacy
// execute is not an acceptable fallback for scoped hide/inventory proof.
type surfaceLegacyOnly struct{ nativePlatform }

type surfaceJob struct {
	result   chan surfaceReply
	finished chan struct{}
	cancel   context.CancelFunc
}
type surfaceReply struct {
	raw json.RawMessage
	err error
}
type surfaceFixture struct {
	t         *testing.T
	backend   *Backend
	transport *bridge.Transport
	frame     bridge.NativeFrame
	resolver  *surfaceResolver
	platform  *surfacePlatform
	mu        sync.Mutex
	gates     []*surfaceGate
	jobs      []*surfaceJob
}

func newSurfaceFixture(t *testing.T, managed bool) *surfaceFixture {
	t.Helper()
	p := &surfacePlatform{tabs: map[surfaceScope]map[string]*surfaceTab{}, legacy: map[string]bool{}, evalEntered: make(chan struct{})}
	resolver := &surfaceResolver{platform: p}
	backend, err := NewNative(NativeOptions{Resolver: resolver, Events: surfaceEvents{}})
	if err != nil {
		t.Fatal(err)
	}
	p.original = backend.platform
	if managed {
		backend.platform = p
	} else {
		backend.platform = &surfaceLegacyOnly{nativePlatform: p}
	}
	transport := bridge.NewTransport(bridge.Services{Browser: New(backend)})
	resolver.owner = transport
	generation, err := transport.AttachView(1, bridge.View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	f := &surfaceFixture{t: t, backend: backend, transport: transport, frame: bridge.NativeFrame{ViewID: 1, Generation: generation, MainFrame: true, URL: "wails://wails/index.html#/browser", Origin: "wails://wails"}, resolver: resolver, platform: p}
	t.Cleanup(func() {
		f.mu.Lock()
		gates := append([]*surfaceGate{}, f.gates...)
		jobs := append([]*surfaceJob{}, f.jobs...)
		f.mu.Unlock()
		for _, job := range jobs {
			job.cancel()
		}
		for _, gate := range gates {
			gate.open()
		}
		p.cancelEvals()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := backend.Close(ctx); err != nil {
			t.Error("original backend cleanup", err)
		}
		for _, job := range jobs {
			select {
			case <-job.finished:
			case <-time.After(time.Second):
				t.Error("unjoined original surface request after cleanup")
			}
		}
	})
	return f
}
func (f *surfaceFixture) gate() *surfaceGate {
	g := newSurfaceGate()
	f.mu.Lock()
	f.gates = append(f.gates, g)
	f.mu.Unlock()
	return g
}
func (f *surfaceFixture) dispatchFrame(frame bridge.NativeFrame, name string, args any) (json.RawMessage, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	return f.transport.Dispatch(context.Background(), frame, bridge.Request{Command: name, Args: raw})
}
func (f *surfaceFixture) dispatch(name string, args any) (json.RawMessage, error) {
	return f.dispatchFrame(f.frame, name, args)
}
func (f *surfaceFixture) start(name string, args any) *surfaceJob {
	raw, err := json.Marshal(args)
	if err != nil {
		f.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &surfaceJob{result: make(chan surfaceReply, 1), finished: make(chan struct{}), cancel: cancel}
	f.mu.Lock()
	f.jobs = append(f.jobs, job)
	f.mu.Unlock()
	go func() {
		defer close(job.finished)
		reply, err := f.transport.Dispatch(ctx, f.frame, bridge.Request{Command: name, Args: raw})
		job.result <- surfaceReply{reply, err}
	}()
	return job
}
func (f *surfaceFixture) await(job *surfaceJob) surfaceReply {
	f.t.Helper()
	select {
	case reply := <-job.result:
		return reply
	case <-time.After(time.Second):
		f.t.Fatal("original surface request did not settle")
		return surfaceReply{}
	}
}
func (f *surfaceFixture) begin(request string) string {
	f.t.Helper()
	raw, err := f.dispatch("browser_surface_begin", map[string]any{"requestId": request})
	if err != nil {
		f.t.Fatal(err)
	}
	var receipt struct {
		Lifetime string `json:"lifetime"`
	}
	if json.Unmarshal(raw, &receipt) != nil || receipt.Lifetime == "" {
		f.t.Fatal("invalid actual begin receipt", string(raw))
	}
	return receipt.Lifetime
}

type surfaceReceipt struct {
	RequestID string  `json:"requestId"`
	Lifetime  string  `json:"lifetime"`
	Revision  string  `json:"revision"`
	State     string  `json:"state"`
	Epoch     *string `json:"epoch"`
}

// The first helper argument labels fixture intent only. Wire identities are
// always bound to their immutable control or data tuple.
func transitionArgs(_ string, lifetime, revision, desired string) map[string]any {
	return map[string]any{"requestId": lifetime + ":r:" + revision, "lifetime": lifetime, "revision": revision, "desired": desired}
}
func commandArgs(_ string, lifetime, epoch, sequence, operation, id string) map[string]any {
	return map[string]any{"requestId": lifetime + ":e:" + epoch + ":s:" + sequence, "lifetime": lifetime, "epoch": epoch, "sequence": sequence, "operation": operation, "id": id}
}
func (f *surfaceFixture) transition(request, lifetime, revision, desired string, selected bool) surfaceReceipt {
	f.t.Helper()
	args := transitionArgs(request, lifetime, revision, desired)
	if selected {
		args["selectedTab"] = "t0"
		args["rect"] = Rect{9, 10, 320, 240}
	}
	raw, err := f.dispatch("browser_surface_transition", args)
	if err != nil {
		f.t.Fatalf("actual transition failed: %v", err)
	}
	var receipt surfaceReceipt
	if json.Unmarshal(raw, &receipt) != nil || receipt.RequestID != lifetime+":r:"+revision || receipt.Lifetime != lifetime || receipt.Revision != revision || receipt.State != desired {
		f.t.Fatal("wrong transition receipt", string(raw))
	}
	if desired == "resumed" {
		if receipt.Epoch == nil || *receipt.Epoch == "" {
			f.t.Fatal("resume omitted fresh epoch", string(raw))
		}
	} else if receipt.Epoch != nil {
		f.t.Fatal("park/retire returned an epoch", string(raw))
	}
	return receipt
}
func (f *surfaceFixture) open(request, lifetime, epoch, sequence string) {
	f.t.Helper()
	args := commandArgs(request, lifetime, epoch, sequence, "open", "t0")
	args["url"] = "https://example.invalid/original"
	args["rect"] = Rect{1, 2, 300, 200}
	raw, err := f.dispatch("browser_surface_command", args)
	if err != nil || string(raw) != "null" {
		f.t.Fatalf("actual captured-epoch open failed: %s %v", raw, err)
	}
}
func requireSurfaceError(t *testing.T, raw json.RawMessage, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("stale/foreign/conflicting managed operation succeeded: %s", raw)
	}
}
func waitSurfaceGuardRetired(f *surfaceFixture, guard func() error) {
	f.t.Helper()
	if guard == nil {
		f.t.Fatal("native platform received no actual ownership guard")
	}
	ctx, cancel := context.WithCancel(context.Background())
	observer := &surfaceJob{finished: make(chan struct{}), cancel: cancel}
	observed := make(chan error, 1)
	f.mu.Lock()
	f.jobs = append(f.jobs, observer)
	f.mu.Unlock()
	go func() {
		defer close(observer.finished)
		deadline := time.Now().Add(time.Second)
		for iteration := 0; iteration < 100000; iteration++ {
			if guard() != nil {
				observed <- nil
				return
			}
			if time.Now().After(deadline) {
				break
			}
			select {
			case <-ctx.Done():
				observed <- ctx.Err()
				return
			default:
			}
			runtime.Gosched()
		}
		observed <- errors.New("higher control revision did not fence captured original native guard")
	}()
	select {
	case err := <-observed:
		if err != nil {
			f.t.Fatal(err)
		}
	case <-time.After(time.Second):
		f.t.Fatal("original native guard observation blocked; cleanup will release and join its owner")
	}
}

func TestSurfaceResumeCapturedEpochOpenAndRetainedResumeDoNotNavigate(t *testing.T) {
	f := newSurfaceFixture(t, true)
	lifetime := f.begin("host-A")
	first := f.transition("resume-1", lifetime, "1", "resumed", false)
	f.open("open-1", lifetime, *first.Epoch, "1")
	scope := surfaceScope{bridge.EventTarget{ViewID: f.frame.ViewID, Generation: f.frame.Generation}, lifetime}
	f.platform.mu.Lock()
	f.platform.tabs[scope]["t0"].form = "unsent original form"
	f.platform.mu.Unlock()
	before, _ := f.platform.copyTab(scope, "t0")
	f.transition("park-2", lifetime, "2", "parked", false)
	parked, _ := f.platform.copyTab(scope, "t0")
	if parked.Visible {
		t.Fatal("park receipt left owned native tab visible")
	}
	second := f.transition("resume-3", lifetime, "3", "resumed", true)
	after, _ := f.platform.copyTab(scope, "t0")
	if *second.Epoch == *first.Epoch || !after.Visible || after.object != before.object || after.form != before.form || after.URL != before.URL || after.Rect != (Rect{9, 10, 320, 240}) {
		t.Fatal("resume did not reveal exact retained native object/state", before, after)
	}
	if f.platform.count("open") != 1 || f.platform.count("navigate") != 0 {
		t.Fatal("park/resume navigated or recreated retained tab")
	}
	raw, err := f.dispatch("browser_surface_command", commandArgs("fresh-show", lifetime, *second.Epoch, "1", "show", "t0"))
	if err != nil || string(raw) != "null" {
		t.Fatal("fresh epoch did not start a fresh sequence", string(raw), err)
	}
}

func TestSurfaceHigherParkFencesDelayedOldOpenAndWaitsItsOriginalCallbackACK(t *testing.T) {
	f := newSurfaceFixture(t, true)
	lifetime := f.begin("host-A")
	resumed := f.transition("resume", lifetime, "1", "resumed", false)
	gate := f.gate()
	var guard func() error
	f.platform.mu.Lock()
	f.platform.beforeCommand = func(current func() error) { guard = current; gate.hold() }
	f.platform.mu.Unlock()
	args := commandArgs("delayed-open", lifetime, *resumed.Epoch, "1", "open", "t0")
	args["url"] = "https://example.invalid/late"
	args["rect"] = Rect{1, 2, 300, 200}
	opening := f.start("browser_surface_command", args)
	select {
	case <-gate.entered:
	case <-time.After(time.Second):
		t.Fatal("original command callback never entered")
	}
	parking := f.start("browser_surface_transition", transitionArgs("park", lifetime, "2", "parked"))
	waitSurfaceGuardRetired(f, guard)
	select {
	case reply := <-parking.result:
		t.Fatalf("park acknowledged before original callback ACK: %s %v", reply.raw, reply.err)
	case <-time.After(20 * time.Millisecond):
	}
	gate.open()
	if reply := f.await(opening); reply.err == nil {
		t.Fatal("delayed old-epoch open succeeded after higher park")
	}
	if reply := f.await(parking); reply.err != nil {
		t.Fatal(reply.err)
	}
	if f.platform.count("open") != 0 {
		t.Fatal("old open created native effect after fence")
	}
	show := commandArgs("stale-show", lifetime, *resumed.Epoch, "2", "show", "t0")
	raw, err := f.dispatch("browser_surface_command", show)
	requireSurfaceError(t, raw, err)
}

func TestSurfaceParkWaitsResolverACKAfterOriginalNativeEffectReturned(t *testing.T) {
	f := newSurfaceFixture(t, true)
	lifetime := f.begin("host-A")
	resumed := f.transition("resume", lifetime, "1", "resumed", false)
	gate := f.gate()
	f.resolver.mu.Lock()
	f.resolver.ackGate = gate
	f.resolver.mu.Unlock()
	args := commandArgs("open", lifetime, *resumed.Epoch, "1", "open", "t0")
	args["url"] = "https://example.invalid/original"
	args["rect"] = Rect{1, 2, 300, 200}
	opening := f.start("browser_surface_command", args)
	select {
	case <-gate.entered:
	case <-time.After(time.Second):
		t.Fatal("resolver did not retain original effect ACK")
	}
	f.platform.mu.Lock()
	guard := f.platform.latestGuard
	f.platform.mu.Unlock()
	parking := f.start("browser_surface_transition", transitionArgs("park", lifetime, "2", "parked"))
	waitSurfaceGuardRetired(f, guard)
	select {
	case reply := <-parking.result:
		t.Fatalf("native-effect return substituted for original resolver ACK: %s %v", reply.raw, reply.err)
	case <-time.After(20 * time.Millisecond):
	}
	gate.open()
	f.await(opening)
	if reply := f.await(parking); reply.err != nil {
		t.Fatal(reply.err)
	}
	scope := surfaceScope{bridge.EventTarget{ViewID: 1, Generation: f.frame.Generation}, lifetime}
	if tab, _ := f.platform.copyTab(scope, "t0"); tab.Visible {
		t.Fatal("final park inventory did not hide original effect")
	}
}

func TestSurfaceTransitionRetryConflictStaleRevisionAndRetirement(t *testing.T) {
	f := newSurfaceFixture(t, true)
	lifetime := f.begin("host-A")
	first := f.transition("resume", lifetime, "1", "resumed", false)
	effects := f.platform.count("transition-resumed")
	again := f.transition("resume", lifetime, "1", "resumed", false)
	if *again.Epoch != *first.Epoch || f.platform.count("transition-resumed") != effects {
		t.Fatal("exact transition retry repeated native effects or issued fresh epoch")
	}
	malformedID := transitionArgs("different-request", lifetime, "1", "resumed")
	malformedID["requestId"] = "not-the-control-tuple"
	for _, args := range []map[string]any{malformedID, transitionArgs("resume", lifetime, "1", "parked")} {
		raw, err := f.dispatch("browser_surface_transition", args)
		requireSurfaceError(t, raw, err)
	}
	f.transition("park", lifetime, "2", "parked", false)
	raw, err := f.dispatch("browser_surface_transition", transitionArgs("resume", lifetime, "1", "resumed"))
	requireSurfaceError(t, raw, err)
	f.transition("retire", lifetime, "3", "retired", false)
	raw, err = f.dispatch("browser_surface_transition", transitionArgs("revive", lifetime, "4", "resumed"))
	requireSurfaceError(t, raw, err)
}

func TestSurfaceCommandSequenceRetryConflictAndBusyDoNotRepeatOrSkipEffects(t *testing.T) {
	f := newSurfaceFixture(t, true)
	lifetime := f.begin("host-A")
	resumed := f.transition("resume", lifetime, "1", "resumed", false)
	gate := f.gate()
	f.resolver.mu.Lock()
	f.resolver.ackGate = gate
	f.resolver.mu.Unlock()
	open := commandArgs("open", lifetime, *resumed.Epoch, "1", "open", "t0")
	open["url"] = "https://example.invalid/original"
	open["rect"] = Rect{1, 2, 300, 200}
	first := f.start("browser_surface_command", open)
	select {
	case <-gate.entered:
	case <-time.After(time.Second):
		t.Fatal("command was not held through original ACK")
	}
	retry := f.start("browser_surface_command", open)
	var earlyRetry *surfaceReply
	select {
	case reply := <-retry.result:
		earlyRetry = &reply
		if reply.err == nil && string(reply.raw) == "null" {
			t.Fatal("exact accepted retry fabricated early completion")
		}
	case <-time.After(20 * time.Millisecond):
	}
	busy := commandArgs("show-next", lifetime, *resumed.Epoch, "2", "show", "t0")
	busyReply := f.await(f.start("browser_surface_command", busy))
	raw, err := busyReply.raw, busyReply.err
	requireSurfaceError(t, raw, err)
	gate.open()
	if reply := f.await(first); reply.err != nil {
		t.Fatal(reply.err)
	}
	// The concurrent exact retry may finish with the original result or an
	// explicit pending error. It must never repeat the actual native effect.
	if earlyRetry == nil {
		f.await(retry)
	}
	raw, err = f.dispatch("browser_surface_command", open)
	if err != nil || string(raw) != "null" || f.platform.count("open") != 1 || f.platform.commandEntries.Load() != 1 {
		t.Fatal("exact completed retry repeated native entry or changed original effect/result", string(raw), err)
	}
	conflict := commandArgs("changed-open", lifetime, *resumed.Epoch, "1", "open", "t0")
	conflict["url"] = "https://example.invalid/changed"
	conflict["rect"] = Rect{1, 2, 300, 200}
	raw, err = f.dispatch("browser_surface_command", conflict)
	requireSurfaceError(t, raw, err)
	raw, err = f.dispatch("browser_surface_command", busy)
	if err != nil || string(raw) != "null" {
		t.Fatal("busy refusal consumed next sequence", string(raw), err)
	}
	gap := commandArgs("gap", lifetime, *resumed.Epoch, "4", "hide", "t0")
	raw, err = f.dispatch("browser_surface_command", gap)
	requireSurfaceError(t, raw, err)
	next := commandArgs("next", lifetime, *resumed.Epoch, "3", "hide", "t0")
	raw, err = f.dispatch("browser_surface_command", next)
	if err != nil {
		t.Fatal("out-of-order refusal advanced high-water", err)
	}
}

func TestSurfaceSiblingAndForeignDocumentTokensNeverMutateAnotherOwner(t *testing.T) {
	f := newSurfaceFixture(t, true)
	a, b := f.begin("host-A"), f.begin("host-B")
	ea := f.transition("a-resume", a, "1", "resumed", false)
	eb := f.transition("b-resume", b, "1", "resumed", false)
	f.open("a-open", a, *ea.Epoch, "1")
	f.open("b-open", b, *eb.Epoch, "1")
	wrong := commandArgs("mixed", a, *eb.Epoch, "2", "close", "t0")
	raw, err := f.dispatch("browser_surface_command", wrong)
	requireSurfaceError(t, raw, err)
	generation, err := f.transport.AttachView(2, bridge.View{Label: "w2", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	foreign := f.frame
	foreign.ViewID = 2
	foreign.Generation = generation
	raw, err = f.dispatchFrame(foreign, "browser_surface_transition", transitionArgs("foreign", a, "2", "retired"))
	requireSurfaceError(t, raw, err)
	otherTransport := bridge.NewTransport(bridge.Services{Browser: New(f.backend)})
	otherGeneration, err := otherTransport.AttachView(1, bridge.View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	otherFrame := f.frame
	otherFrame.Generation = otherGeneration
	foreignPayload, _ := json.Marshal(transitionArgs("foreign-transport", a, "2", "retired"))
	raw, err = otherTransport.Dispatch(context.Background(), otherFrame, bridge.Request{Command: "browser_surface_transition", Args: foreignPayload})
	if !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatalf("foreign transport fenced actual owner with colliding native target: %s %v", raw, err)
	}
	f.transition("a-retire", a, "2", "retired", false)
	scopeB := surfaceScope{bridge.EventTarget{ViewID: 1, Generation: f.frame.Generation}, b}
	if tab, ok := f.platform.copyTab(scopeB, "t0"); !ok || !tab.Visible {
		t.Fatal("retiring sibling destroyed another lifetime's t0")
	}
}

func TestSurfaceParkInventoryFailureDoesNotProduceProofOrRestoreOldEpoch(t *testing.T) {
	f := newSurfaceFixture(t, true)
	lifetime := f.begin("host-A")
	resumed := f.transition("resume", lifetime, "1", "resumed", false)
	f.open("open", lifetime, *resumed.Epoch, "1")
	f.platform.mu.Lock()
	f.platform.failHide = true
	f.platform.mu.Unlock()
	raw, err := f.dispatch("browser_surface_transition", transitionArgs("failed-park", lifetime, "2", "parked"))
	requireSurfaceError(t, raw, err)
	raw, err = f.dispatch("browser_surface_command", commandArgs("old-show", lifetime, *resumed.Epoch, "2", "show", "t0"))
	requireSurfaceError(t, raw, err)
	f.platform.mu.Lock()
	f.platform.failHide = false
	f.platform.mu.Unlock()
	f.transition("retry-higher", lifetime, "3", "parked", false)
}

func TestSurfaceUnsupportedManagedPlatformRefusesProofWithoutOrdinaryFallback(t *testing.T) {
	f := newSurfaceFixture(t, false)
	lifetime := f.begin("host-A")
	raw, err := f.dispatch("browser_surface_transition", transitionArgs("resume", lifetime, "1", "resumed"))
	if err == nil || !errors.Is(err, nativebridge.ErrPlatform) {
		t.Fatalf("unsupported native platform produced managed proof: %s %v", raw, err)
	}
	if len(f.platform.effects) != 0 {
		t.Fatal("ordinary execute was substituted for managed platform")
	}
}

func TestSurfaceEvalWaitIsOutsideNativeACKAndRetireEndsOriginalPendingResult(t *testing.T) {
	f := newSurfaceFixture(t, true)
	lifetime := f.begin("host-A")
	resumed := f.transition("resume", lifetime, "1", "resumed", false)
	f.open("initial-open", lifetime, *resumed.Epoch, "1")
	args := commandArgs("eval", lifetime, *resumed.Epoch, "2", "eval", "t0")
	args["js"] = "new Promise(()=>{})"
	evaluation := f.start("browser_surface_command", args)
	select {
	case <-f.platform.evalEntered:
	case <-time.After(time.Second):
		t.Fatal("managed async eval never entered native callback")
	}
	// A JS result remains pending, but the next native entry and control park
	// must not be trapped behind that separate result wait on AppKit.
	next := commandArgs("open-next", lifetime, *resumed.Epoch, "3", "open", "t0")
	next["url"] = "https://example.invalid/after-eval-entry"
	next["rect"] = Rect{1, 2, 300, 200}
	deadline := time.Now().Add(time.Second)
	entered := false
	for attempt := 0; attempt < 1000 && time.Now().Before(deadline); attempt++ {
		reply := f.await(f.start("browser_surface_command", next))
		if reply.err == nil {
			entered = true
			break
		}
		runtime.Gosched()
	}
	if !entered {
		t.Fatal("asynchronous JS result blocked later native entry")
	}
	f.transition("park", lifetime, "2", "parked", false)
	f.transition("retire", lifetime, "3", "retired", false)
	reply := f.await(evaluation)
	if reply.err == nil || f.platform.evalCancels.Load() != 1 {
		t.Fatal("retire did not end original pending eval owner exactly once", string(reply.raw), reply.err, f.platform.evalCancels.Load())
	}
}

func TestSurfaceStrictRevisionAndSequenceWireNeverReachNativeEffects(t *testing.T) {
	f := newSurfaceFixture(t, true)
	lifetime := f.begin("host-A")
	for _, revision := range []any{"0", "01", "-1", "18446744073709551616", 1, nil} {
		args := transitionArgs("bad", lifetime, "1", "resumed")
		args["revision"] = revision
		raw, err := f.dispatch("browser_surface_transition", args)
		if !errors.Is(err, bridge.ErrArguments) {
			t.Fatalf("invalid canonical revision reached protocol: %s %v", raw, err)
		}
	}
	resumed := f.transition("resume", lifetime, "1", "resumed", false)
	for _, sequence := range []any{"0", "01", "-1", "18446744073709551616", 1, nil} {
		args := commandArgs(fmt.Sprint("bad-", sequence), lifetime, *resumed.Epoch, "1", "show", "t0")
		args["sequence"] = sequence
		raw, err := f.dispatch("browser_surface_command", args)
		if !errors.Is(err, bridge.ErrArguments) {
			t.Fatalf("invalid canonical sequence reached protocol: %s %v", raw, err)
		}
	}
	wrongID := commandArgs("wrong-id", lifetime, *resumed.Epoch, "1", "show", "t0")
	wrongID["requestId"] = "reusable-arbitrary-id"
	raw, err := f.dispatch("browser_surface_command", wrongID)
	if !errors.Is(err, bridge.ErrArguments) {
		t.Fatalf("unbound request ID reached data protocol: %s %v", raw, err)
	}
	if f.platform.commandEntries.Load() != 0 {
		t.Fatal("invalid wire reached native command")
	}
}

func TestSurfaceLegacyUnclaimedBrowserOperationsRemainOnOriginalPath(t *testing.T) {
	f := newSurfaceFixture(t, true)
	raw, err := f.dispatch("browser_open", map[string]any{"id": "legacy", "url": "HTTP://EXAMPLE.INVALID:80/a/../b", "x": -2, "y": 3, "width": 0, "height": -1})
	if err != nil || string(raw) != "null" {
		t.Fatal("legacy open changed", string(raw), err)
	}
	raw, err = f.dispatch("browser_show", map[string]any{"id": "legacy"})
	if err != nil || string(raw) != "null" {
		t.Fatal("legacy show changed", string(raw), err)
	}
	if f.platform.count("legacy-open") != 1 || f.platform.count("legacy-show") != 1 {
		t.Fatal("legacy operations did not retain original path")
	}
}
