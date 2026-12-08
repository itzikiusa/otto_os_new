package daemon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/notifications"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type notificationHostFixture struct {
	store  *state.Store
	tokens *auth.Repo
	bus    *events.Bus
	token  string
	dir    string
}

func newNotificationHostFixture(t *testing.T) *notificationHostFixture {
	t.Helper()
	s, e := featureFixtureStore(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	// Consumers use dir for validation markers and file-backed feature state;
	// it must follow the clone database rather than its outer temporary root.
	dir, e := ownedStateDirectory(context.Background(), s)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	u, e := identity.New(s).Create(context.Background(), "notifications-root", "private-hash", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	tokens := auth.New(s)
	token, e := tokens.Issue(context.Background(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	return &notificationHostFixture{s, tokens, bus, token, dir}
}
func (f *notificationHostFixture) compose(t *testing.T, parent context.Context) *notificationsRuntime {
	t.Helper()
	r, e := composeNotifications(parent, f.store, f.tokens, f.bus)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	return r
}
func (f *notificationHostFixture) request(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+f.token)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}
func TestNotificationsHostActualHTTPBorrowedStoreBusAndDispatch(t *testing.T) {
	f := newNotificationHostFixture(t)
	r := f.compose(t, context.Background())
	sub := f.bus.Subscribe()
	defer sub.Close()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, f.request("PUT", "/api/v1/notifications/settings", `{"expiry_threshold_days":7,"native_enabled":false,"session_events":true}`))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	settings, e := r.repo.GetSettings(context.Background())
	if e != nil || settings.ExpiryThresholdDays != 7 || !settings.NativeOnWaiting {
		t.Fatal(settings, e)
	}
	if _, e = sub.TryRecv(); !errors.Is(e, events.ErrEmpty) {
		t.Fatal("settings emitted changed", e)
	}
	n, e := r.service.Create(context.Background(), notifications.NewNotice{Kind: events.NoticeKindSystem, Severity: events.NoticeSeverityInfo, Title: "private", Body: "fixture"})
	if e != nil {
		t.Fatal(e)
	}
	ev, e := sub.TryRecv()
	if e != nil || ev.TypeName() != "notification" {
		t.Fatal(ev, e)
	}
	h := dispatchNotifications(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	for _, tc := range []struct {
		method, path string
		want         int
	}{{"GET", "/api/v1/notifications", 200}, {"HEAD", "/api/v1/notifications/settings", 200}, {"GET", "/api/v1/notifications/x", 405}, {"POST", "/api/v1/notifications", 405}, {"DELETE", "/api/v1/notifications/%2F", 204}, {"GET", "/api/v1/notifications/x/unknown", 418}, {"GET", "/api/v1/notifications/", 418}} {
		w = httptest.NewRecorder()
		h.ServeHTTP(w, f.request(tc.method, tc.path, ""))
		if w.Code != tc.want {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
	if e := r.Close(); e != nil {
		t.Fatal(e)
	}
	if e = f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed store closed", e)
	}
	if _, e = r.repo.Get(context.Background(), n.ID); e != nil {
		t.Fatal("persisted notice lost", e)
	}
	if _, e = f.bus.Publish(events.Notice{Level: "info", Title: "still alive"}); e != nil {
		t.Fatal("borrowed bus closed", e)
	}
}

type notificationHostBody struct {
	entered, closed     chan struct{}
	readOnce, closeOnce sync.Once
	reads, closes       atomic.Int32
}

func newNotificationHostBody() *notificationHostBody {
	return &notificationHostBody{entered: make(chan struct{}), closed: make(chan struct{})}
}
func (b *notificationHostBody) Read([]byte) (int, error) {
	b.reads.Add(1)
	b.readOnce.Do(func() { close(b.entered) })
	<-b.closed
	return 0, io.ErrClosedPipe
}
func (b *notificationHostBody) Close() error {
	b.closes.Add(1)
	b.closeOnce.Do(func() { close(b.closed) })
	return nil
}
func notificationHostBodyRequest(f *notificationHostFixture, b io.ReadCloser) *http.Request {
	r := f.request("PUT", "/api/v1/notifications/settings", "")
	r.Body = b
	r.Header.Set("Content-Type", "application/json")
	return r
}
func untouchedNotificationHostBody(t *testing.T, b *notificationHostBody) {
	t.Helper()
	if b.reads.Load() != 0 || b.closes.Load() != 0 {
		t.Fatal("unadmitted body touched", b.reads.Load(), b.closes.Load())
	}
}
func TestNotificationsHostCloseInterruptsAcceptedJSONAndFencesNewBodies(t *testing.T) {
	f := newNotificationHostFixture(t)
	r := f.compose(t, context.Background())
	b := newNotificationHostBody()
	defer b.Close()
	req := notificationHostBodyRequest(f, b)
	done := make(chan struct{})
	go func() { defer close(done); r.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-b.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("accepted body not read")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		b.Close()
		<-closed
		t.Fatal("Close required manual body interruption")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("accepted handler not joined")
	}
	if b.closes.Load() != 1 {
		t.Fatal("accepted original body close count", b.closes.Load())
	}
	newBody := newNotificationHostBody()
	defer newBody.Close()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, notificationHostBodyRequest(f, newBody))
	if w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	untouchedNotificationHostBody(t, newBody)
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal(e)
	}
}

type notificationHostJoinBody struct {
	*notificationHostBody
	started, mayReturn chan struct{}
	once               sync.Once
	deadline           *atomic.Bool
	beforeDeadline     atomic.Bool
}

func (b *notificationHostJoinBody) Close() error {
	b.once.Do(func() {
		if !b.deadline.Load() {
			b.beforeDeadline.Store(true)
		}
		b.notificationHostBody.Close()
		close(b.started)
	})
	<-b.mayReturn
	return nil
}

type notificationHostWriter struct {
	*httptest.ResponseRecorder
	deadline *atomic.Bool
	wrote    chan struct{}
	once     sync.Once
}

func (w *notificationHostWriter) SetReadDeadline(time.Time) error { w.deadline.Store(true); return nil }
func (w *notificationHostWriter) Write(b []byte) (int, error) {
	w.once.Do(func() { close(w.wrote) })
	return w.ResponseRecorder.Write(b)
}
func (w *notificationHostWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

type notificationWrappedBody struct {
	io.ReadCloser
	closed *atomic.Bool
}

func (b notificationWrappedBody) Close() error { b.closed.Store(true); return nil }
func TestNotificationsHostOriginalBodyDeadlineAndCallbackJoin(t *testing.T) {
	f := newNotificationHostFixture(t)
	r := f.compose(t, context.Background())
	deadline := &atomic.Bool{}
	b := &notificationHostJoinBody{notificationHostBody: newNotificationHostBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: deadline}
	var once sync.Once
	release := func() { once.Do(func() { close(b.mayReturn) }) }
	defer release()
	defer b.notificationHostBody.Close()
	var substituteClosed atomic.Bool
	actual := r.handler
	r.handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		req.Body = notificationWrappedBody{req.Body, &substituteClosed}
		actual.ServeHTTP(w, req)
	})
	w := &notificationHostWriter{ResponseRecorder: httptest.NewRecorder(), deadline: deadline, wrote: make(chan struct{})}
	handled := make(chan struct{})
	go func() { defer close(handled); r.ServeHTTP(w, notificationHostBodyRequest(f, b)) }()
	select {
	case <-b.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("body did not enter")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case <-b.started:
	case <-time.After(3 * time.Second):
		t.Fatal("original close callback not entered")
	}
	select {
	case <-w.wrote:
	case <-time.After(3 * time.Second):
		t.Fatal("interrupted handler did not leave extractor")
	}
	if b.beforeDeadline.Load() {
		t.Fatal("original body Close preceded read deadline")
	}
	if substituteClosed.Load() {
		t.Fatal("closed downstream substitute instead of original")
	}
	select {
	case <-closed:
		t.Fatal("Close returned before original Body.Close callback joined")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("callback not joined")
	}
	<-handled
}
func TestNotificationsHostParentAndCallerCancelInterruptAcceptedBody(t *testing.T) {
	for _, caller := range []bool{false, true} {
		t.Run(map[bool]string{false: "parent", true: "caller"}[caller], func(t *testing.T) {
			f := newNotificationHostFixture(t)
			parent, cancelParent := context.WithCancel(context.Background())
			defer cancelParent()
			r := f.compose(t, parent)
			b := newNotificationHostBody()
			defer b.Close()
			req := notificationHostBodyRequest(f, b)
			ctx, cancelCaller := context.WithCancel(req.Context())
			defer cancelCaller()
			req = req.WithContext(ctx)
			done := make(chan struct{})
			go func() { defer close(done); r.ServeHTTP(httptest.NewRecorder(), req) }()
			select {
			case <-b.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("not admitted")
			}
			if caller {
				cancelCaller()
			} else {
				cancelParent()
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				b.Close()
				<-done
				t.Fatal("cancellation did not close/join accepted body")
			}
			if b.closes.Load() != 1 {
				t.Fatal(b.closes.Load())
			}
			if !caller {
				unadmitted := newNotificationHostBody()
				defer unadmitted.Close()
				w := httptest.NewRecorder()
				r.ServeHTTP(w, notificationHostBodyRequest(f, unadmitted))
				if w.Code != 503 {
					t.Fatal(w.Code)
				}
				untouchedNotificationHostBody(t, unadmitted)
			}
		})
	}
}
func TestNotificationsHostValidationMarkerAndRequiredInputsHaveNoActivation(t *testing.T) {
	f := newNotificationHostFixture(t)
	sub := f.bus.Subscribe()
	defer sub.Close()
	marker := filepath.Join(f.dir, "OTTO_MIGRATION_VALIDATION_ONLY")
	if e := os.WriteFile(marker, []byte("private validation snapshot"), 0600); e != nil {
		t.Fatal(e)
	}
	before, e := os.ReadDir(f.dir)
	if e != nil {
		t.Fatal(e)
	}
	if r, e := composeNotifications(context.Background(), f.store, f.tokens, f.bus); e == nil || r != nil || !strings.Contains(e.Error(), "validation-only") {
		t.Fatal(r, e)
	}
	after, e := os.ReadDir(f.dir)
	if e != nil || len(after) != len(before) {
		t.Fatal(before, after, e)
	}
	for _, table := range []string{"notifications", "notification_settings"} {
		var n int
		if e := f.store.Reader.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); e != nil || n != 0 {
			t.Fatal(table, n, e)
		}
	}
	if _, e := sub.TryRecv(); !errors.Is(e, events.ErrEmpty) {
		t.Fatal(e)
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal(e)
	}
	for _, which := range []int{0, 1, 2, 3} {
		var parent context.Context = context.Background()
		s, tokens, bus := f.store, f.tokens, f.bus
		switch which {
		case 0:
			parent = nil
		case 1:
			s = nil
		case 2:
			tokens = nil
		case 3:
			bus = nil
		}
		if r, e := composeNotifications(parent, s, tokens, bus); e == nil || r != nil {
			t.Fatal(which, r, e)
		}
	}
}
