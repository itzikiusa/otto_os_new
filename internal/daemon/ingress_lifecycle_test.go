package daemon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/events"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func ingressWait(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("did not join " + what)
	}
}
func TestApplicationIngressStopsHeldStreamBeforeHTTPJoin(t *testing.T) {
	t.Parallel()
	entered, cancelled, transport, handled := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	var stops atomic.Int32
	stopStarted, stopReleased := make(chan struct{}), make(chan struct{})
	var release sync.Once
	unblock := func() { release.Do(func() { close(stopReleased) }) }
	defer unblock()
	h, e := newApplicationIngress(context.Background(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(cancelled)
		<-transport
	}), func() { stops.Add(1); close(stopStarted); <-stopReleased; close(transport) })
	if e != nil {
		t.Fatal(e)
	}
	defer func() { unblock(); h.Close() }()
	go func() {
		defer close(handled)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/held-stream", nil))
	}()
	ingressWait(t, entered, "held stream admission")
	h.BeginClose()
	ingressWait(t, cancelled, "request cancellation")
	ingressWait(t, stopStarted, "transport stop starts during BeginClose")
	select {
	case <-handled:
		t.Fatal("stream returned before independently owned transport stop")
	default:
	}
	joined := make(chan struct{})
	go func() { defer close(joined); h.Close() }()
	select {
	case <-joined:
		t.Fatal("Close returned before independent stop joined")
	default:
	}
	unblock()
	ingressWait(t, joined, "two phase stream shutdown")
	ingressWait(t, handled, "stream callback")
	h.Close()
	if stops.Load() != 1 {
		t.Fatal("transport stop not once", stops.Load())
	}
}
func TestApplicationIngressFailedOwnerStillStopsStreamAndRetainsBorrowedOwners(t *testing.T) {
	t.Parallel()
	f, _, _ := workbenchActualFixture(t)
	old := f.app.ingress
	entered, cancelled, transport, handled := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	h, e := newApplicationIngress(f.app.ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(cancelled)
		<-transport
	}), func() { close(transport) }, old.Close)
	if e != nil {
		t.Fatal(e)
	}
	f.app.ingress = h
	f.app.handler = h
	var assets atomic.Int32
	originalAssets := f.app.closeAssets
	f.app.closeAssets = func() {
		assets.Add(1)
		if originalAssets != nil {
			originalAssets()
		}
	}
	go func() {
		defer close(handled)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/held-stream", nil))
	}()
	ingressWait(t, entered, "failed owner stream admission")
	ownerFailure := errors.New("private simulated unproved native owner")
	failureObserved := false
	closed := make(chan struct{})
	var joined bool
	go func() {
		defer close(closed)
		joined = f.app.closeWithIngress(func() bool { failureObserved = ownerFailure != nil; return false })
	}()
	ingressWait(t, closed, "failed owner safe HTTP close")
	ingressWait(t, cancelled, "failed owner cancellation")
	ingressWait(t, handled, "failed owner held stream")
	if joined || !failureObserved {
		t.Fatal("unproved domain owner falsely reported joined")
	}
	if assets.Load() != 0 {
		t.Fatal("borrowed assets released after unproved owner")
	}
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed Store released", e)
	}
	sub := f.app.eventBus.Subscribe()
	defer sub.Close()
	if _, e = f.app.eventBus.Publish(events.WorkbenchDocChanged{WorkspaceID: "private", UserID: "private", DocID: "probe"}); e != nil {
		t.Fatal("shared bus released on failed owner", e)
	}
}

type ingressHeldCloseBody struct {
	entered, closing, readReleased, closeReleased chan struct{}
	readOnce, closeOnce                           sync.Once
}

func (b *ingressHeldCloseBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.entered) })
	<-b.readReleased
	return 0, io.ErrClosedPipe
}
func (b *ingressHeldCloseBody) Close() error {
	b.closeOnce.Do(func() { close(b.closing); close(b.readReleased) })
	<-b.closeReleased
	return nil
}
func TestApplicationIngressJoinsOriginalBodyCallbackAfterTransportStops(t *testing.T) {
	t.Parallel()
	b := &ingressHeldCloseBody{entered: make(chan struct{}), closing: make(chan struct{}), readReleased: make(chan struct{}), closeReleased: make(chan struct{})}
	var release sync.Once
	unblock := func() { release.Do(func() { close(b.closeReleased) }) }
	defer unblock()
	transport := make(chan struct{})
	h, e := newApplicationIngress(context.Background(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.ReadAll(r.Body) }), func() { close(transport) })
	if e != nil {
		t.Fatal(e)
	}
	defer func() { unblock(); h.Close() }()
	r := httptest.NewRequest("POST", "/body", nil)
	r.Body = b
	handled := make(chan struct{})
	go func() { defer close(handled); h.ServeHTTP(httptest.NewRecorder(), r) }()
	ingressWait(t, b.entered, "body read")
	h.BeginClose()
	ingressWait(t, b.closing, "original Close callback")
	joined := make(chan struct{})
	go func() { defer close(joined); h.Close() }()
	ingressWait(t, transport, "independent transport stop")
	select {
	case <-joined:
		t.Fatal("Close returned while original callback remained blocked")
	default:
	}
	select {
	case <-handled:
		t.Fatal("request released before callback join")
	default:
	}
	unblock()
	ingressWait(t, joined, "original callback completion")
	ingressWait(t, handled, "original request completion")
}
func TestApplicationIngressPassesOriginalWriterAndFencesConcurrentAdmission(t *testing.T) {
	t.Parallel()
	var entered atomic.Int32
	var stops atomic.Int32
	writer := httptest.NewRecorder()
	h, e := newApplicationIngress(context.Background(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if w != writer {
			t.Error("writer interfaces replaced")
		}
		if _, ok := w.(http.Flusher); !ok {
			t.Error("Flusher disappeared")
		}
		entered.Add(1)
		w.Header().Set("X-Original", "yes")
		w.WriteHeader(204)
	}), func() { stops.Add(1) })
	if e != nil {
		t.Fatal(e)
	}
	h.ServeHTTP(writer, httptest.NewRequest("GET", "/active", nil))
	if writer.Code != 204 || writer.Header().Get("X-Original") != "yes" {
		t.Fatal(writer)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); h.BeginClose(); h.Close() }()
	}
	wg.Wait()
	for i := 0; i < 16; i++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/late", nil))
		if w.Code != 503 {
			t.Fatal(w.Code)
		}
	}
	if entered.Load() != 1 || stops.Load() != 1 {
		t.Fatal(entered.Load(), stops.Load())
	}
}
func TestIndependentCoreIngressPreservesActiveAuthHostCORSAndHEAD(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	leaf := f.app.ingress.http.leaf
	for _, tc := range []struct{ method, path, body, who, host, origin string }{{"GET", "/api/v1/health", "", "", "localhost", ""}, {"GET", "/api/v1/settings", "", "", "localhost", ""}, {"PATCH", "/api/v1/settings", "", "", "localhost", ""}, {"PUT", "/api/v1/settings", "{", token, "localhost", ""}, {"GET", "/api/v1/workspaces", "", token, "localhost", ""}, {"HEAD", "/api/v1/workspaces", "", token, "localhost", ""}, {"GET", "/api/v1/workspaces/" + ws + "/connections", "", token, "localhost", ""}, {"GET", "/api/v1/health", "", "", "foreign.invalid", ""}, {"OPTIONS", "/api/v1/workspaces", "", "", "localhost", "http://localhost:5173"}} {
		request := func() *http.Request {
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			r.Host = tc.host
			r.RemoteAddr = "127.0.0.1:1234"
			if tc.who != "" {
				r.Header.Set("Authorization", "Bearer "+tc.who)
			}
			if tc.body != "" {
				r.Header.Set("Content-Type", "application/json")
			}
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
				r.Header.Set("Access-Control-Request-Method", "GET")
			}
			return r
		}
		before, after := httptest.NewRecorder(), httptest.NewRecorder()
		leaf.ServeHTTP(before, request())
		f.app.handler.ServeHTTP(after, request())
		if before.Code != after.Code || before.Body.String() != after.Body.String() || !reflect.DeepEqual(before.Header(), after.Header()) {
			t.Fatalf("active behavior changed %s %s: before%d %v %s after%d %v %s", tc.method, tc.path, before.Code, before.Header(), before.Body.String(), after.Code, after.Header(), after.Body.String())
		}
	}
}

func TestApplicationIngressStartsTransportStopsBeforeFailedDomainJoin(t *testing.T) {
	t.Parallel()
	entered, transport, stopStarted, handled := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, e := newApplicationIngress(parent, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-transport }), func() { close(stopStarted); close(transport) })
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	go func() {
		defer close(handled)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/held-stream", nil))
	}()
	ingressWait(t, entered, "domain-dependent held stream")
	a := &application{ingress: h, ctx: parent, cancel: cancel}
	startedBeforeDomainJoin := false
	proved := a.closeWithIngress(func() bool {
		select {
		case <-stopStarted:
			startedBeforeDomainJoin = true
		case <-time.After(time.Second):
		}
		return false
	})
	ingressWait(t, handled, "failed domain held stream")
	if proved {
		t.Fatal("failed domain falsely marked joined")
	}
	if !startedBeforeDomainJoin {
		t.Fatal("domain join ran before independent transport stop started; would deadlock a stream-dependent owner")
	}
}

func TestApplicationIngressActualAdmissionRaceWithBeginClose(t *testing.T) {
	t.Parallel()
	var leaf atomic.Int32
	h, e := newApplicationIngress(context.Background(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaf.Add(1); <-r.Context().Done(); w.WriteHeader(204) }))
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	gate := make(chan struct{})
	var requests sync.WaitGroup
	var accepted, rejected atomic.Int32
	for i := 0; i < 32; i++ {
		requests.Add(1)
		go func() {
			defer requests.Done()
			<-gate
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", "/race", nil))
			switch w.Code {
			case 204:
				accepted.Add(1)
			case 503:
				rejected.Add(1)
			default:
				t.Errorf("unexpected admission response %d", w.Code)
			}
		}()
	}
	close(gate)
	h.BeginClose()
	h.Close()
	requests.Wait()
	if accepted.Load()+rejected.Load() != 32 || accepted.Load() != leaf.Load() {
		t.Fatal(accepted.Load(), rejected.Load(), leaf.Load())
	}
}
