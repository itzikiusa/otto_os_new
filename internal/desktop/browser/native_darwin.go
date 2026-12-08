//go:build darwin && cgo

package browser

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdint.h>
#include <stdlib.h>
char *otto_browser_execute(uint64_t owner,uint64_t ticket,void *window,void *view,const char *host,const char *operation,const char *arguments);
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"sync"
	"sync/atomic"
	"unsafe"
)

var nativeOwners sync.Map
var nativeSequence atomic.Uint64

type browserEvent struct {
	owner, id, url string
	popup          bool
}
type browserPlatform struct {
	owner           uint64
	backend         *Backend
	touched, closed atomic.Bool
	mu              sync.Mutex
	pending         map[uint64]chan EvalResult
	observations    map[uint64]func(nativebridge.NativeView) error
	events          []browserEvent
	wake            chan struct{}
	eventCtx        context.Context
	stop            context.CancelFunc
	released        chan struct{}
	releaseOnce     sync.Once
}

func newNativePlatform(b *Backend) (nativePlatform, error) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &browserPlatform{owner: nativeSequence.Add(1), backend: b, pending: map[uint64]chan EvalResult{}, observations: map[uint64]func(nativebridge.NativeView) error{}, wake: make(chan struct{}, 1), eventCtx: ctx, stop: cancel, released: make(chan struct{})}
	nativeOwners.Store(p.owner, p)
	go p.deliverEvents()
	return p, nil
}
func (p *browserPlatform) call(ctx context.Context, v nativebridge.NativeView, host, op string, ticket uint64, args any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.closed.Load() && op != "release" {
		return nil, bridge.ErrUnavailable
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	h, o, a := C.CString(host), C.CString(op), C.CString(string(raw))
	defer C.free(unsafe.Pointer(h))
	defer C.free(unsafe.Pointer(o))
	defer C.free(unsafe.Pointer(a))
	p.touched.Store(true)
	result := C.otto_browser_execute(C.uint64_t(p.owner), C.uint64_t(ticket), v.Window, v.WebView, h, o, a)
	if result == nil {
		return nil, errors.New("native browser returned no result")
	}
	defer C.free(unsafe.Pointer(result))
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  *string         `json:"error"`
	}
	if err := json.Unmarshal([]byte(C.GoString(result)), &envelope); err != nil {
		return nil, err
	}
	if envelope.Error != nil {
		return nil, errors.New(*envelope.Error)
	}
	return envelope.Result, nil
}
func (p *browserPlatform) execute(ctx context.Context, v nativebridge.NativeView, owner string, cmd Command) (json.RawMessage, error) {
	return p.call(ctx, v, owner, string(cmd.Operation), 0, cmd)
}
func (p *browserPlatform) evaluate(ctx context.Context, v nativebridge.NativeView, owner, id, js string) (PendingEval, error) {
	ticket := nativeSequence.Add(1)
	ch := make(chan EvalResult, 1)
	p.mu.Lock()
	p.pending[ticket] = ch
	p.mu.Unlock()
	cancel := func() { p.mu.Lock(); delete(p.pending, ticket); p.mu.Unlock() }
	if _, err := p.call(ctx, v, owner, "eval", ticket, map[string]string{"id": id, "js": js}); err != nil {
		cancel()
		return PendingEval{}, err
	}
	return PendingEval{Result: ch, Cancel: cancel}, nil
}
func (p *browserPlatform) observe(ctx context.Context, v nativebridge.NativeView, owner, id string, fn func(nativebridge.NativeView) error) error {
	ticket := nativeSequence.Add(1)
	p.mu.Lock()
	p.observations[ticket] = fn
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.observations, ticket); p.mu.Unlock() }()
	_, err := p.call(ctx, v, owner, "observe", ticket, map[string]string{"id": id})
	return err
}
func (p *browserPlatform) close(ctx context.Context) error {
	p.closed.Store(true)
	p.stop()
	p.mu.Lock()
	for id, ch := range p.pending {
		delete(p.pending, id)
		close(ch)
	}
	p.events = nil
	p.mu.Unlock()
	if !p.touched.Load() {
		nativeOwners.Delete(p.owner)
		return nil
	}
	if _, err := p.call(ctx, nativebridge.NativeView{}, "", "release", 0, nil); err != nil {
		return err
	}
	select {
	case <-p.released:
		nativeOwners.Delete(p.owner)
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (p *browserPlatform) deliverEvents() {
	for {
		select {
		case <-p.eventCtx.Done():
			return
		case <-p.wake:
		}
		for {
			p.mu.Lock()
			if len(p.events) == 0 {
				p.mu.Unlock()
				break
			}
			e := p.events[0]
			p.events[0] = browserEvent{}
			p.events = p.events[1:]
			p.mu.Unlock()
			if p.closed.Load() {
				return
			}
			if e.popup {
				_ = p.backend.options.Events.BrowserNewTab(p.eventCtx, e.owner, e.url)
			} else {
				_ = p.backend.options.Events.BrowserURL(p.eventCtx, e.owner, e.id, e.url)
			}
		}
	}
}

//export ottoBrowserEval
func ottoBrowserEval(owner, ticket C.uint64_t, value, failure *C.char) {
	v, ok := nativeOwners.Load(uint64(owner))
	if !ok {
		return
	}
	p := v.(*browserPlatform)
	p.mu.Lock()
	ch, ok := p.pending[uint64(ticket)]
	if ok {
		delete(p.pending, uint64(ticket))
		result := EvalResult{Value: C.GoString(value)}
		if failure != nil {
			result.Err = errors.New(C.GoString(failure))
		}
		ch <- result
	}
	p.mu.Unlock()
}

func browserEventURL(owner uint64, rawURL string) (*browserPlatform, string) {
	p := activeBrowserOwner(owner)
	if p == nil {
		return nil, ""
	}
	url, err := ParseURL(rawURL)
	if err != nil {
		return nil, ""
	}
	return p, url
}

func browserNewWindowAllowed(owner uint64, rawURL string) bool {
	p, _ := browserEventURL(owner, rawURL)
	return p != nil
}

//export ottoBrowserNewWindowAllowed
func ottoBrowserNewWindowAllowed(owner C.uint64_t, url *C.char) C.int {
	if browserNewWindowAllowed(uint64(owner), C.GoString(url)) {
		return 1
	}
	return 0
}

//export ottoBrowserEvent
func ottoBrowserEvent(owner C.uint64_t, host, id, url *C.char, popup C.int) C.int {
	if queueBrowserEvent(uint64(owner), C.GoString(host), C.GoString(id), C.GoString(url), popup != 0) {
		return 1
	}
	return 0
}

func queueBrowserEvent(owner uint64, host, id, rawURL string, popup bool) bool {
	p, canonical := browserEventURL(owner, rawURL)
	if p == nil {
		return false
	}
	e := browserEvent{owner: host, id: id, url: canonical, popup: popup}
	p.mu.Lock()
	live := !p.closed.Load()
	if live {
		p.events = append(p.events, e)
	}
	p.mu.Unlock()
	if !live {
		return false
	}
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return true
}

//export ottoBrowserValidLabel
func ottoBrowserValidLabel(id *C.char) C.int {
	if validLabel(C.GoString(id)) {
		return 1
	}
	return 0
}

//export ottoBrowserObserve
func ottoBrowserObserve(owner, ticket C.uint64_t, window, view unsafe.Pointer) *C.char {
	v, ok := nativeOwners.Load(uint64(owner))
	if !ok {
		return C.CString("native browser owner is closed")
	}
	p := v.(*browserPlatform)
	if p.closed.Load() {
		return C.CString("native browser owner is closed")
	}
	p.mu.Lock()
	fn := p.observations[uint64(ticket)]
	p.mu.Unlock()
	if fn == nil {
		return C.CString("native browser observation expired")
	}
	if err := fn(nativebridge.NativeView{Window: window, WebView: view}); err != nil {
		return C.CString(err.Error())
	}
	return nil
}

//export ottoBrowserReleased
func ottoBrowserReleased(owner C.uint64_t) {
	if v, ok := nativeOwners.Load(uint64(owner)); ok {
		p := v.(*browserPlatform)
		p.releaseOnce.Do(func() { close(p.released) })
	}
}

func activeBrowserOwner(owner uint64) *browserPlatform {
	value, ok := nativeOwners.Load(owner)
	if !ok {
		return nil
	}
	p := value.(*browserPlatform)
	if p.closed.Load() || p.backend.closed.Load() {
		return nil
	}
	return p
}

//export ottoBrowserAllowed
func ottoBrowserAllowed(owner C.uint64_t) C.int {
	if activeBrowserOwner(uint64(owner)) != nil {
		return 1
	}
	return 0
}
