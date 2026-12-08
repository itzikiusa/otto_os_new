//go:build !otto_apiclient_disabled

package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	grpcclient "otto/internal/apiclient/grpc"
	"otto/internal/auth"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const hostGRPCProto = `syntax="proto3";package hostfixture;service Echo{rpc Read(Message)returns(Message);}message Message{string tenant=1;}`

func newGRPCRuntimeFixture(t *testing.T) (*apiClientHostFixture, *apiClientRuntime, *apiClientGRPCRuntime) {
	t.Helper()
	f := newAPIClientHostFixture(t)
	rest := f.compose(t, context.Background())
	r, e := composeAPIClientGRPC(context.Background(), f.store, f.tokens, f.policy, rest, f.guard)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	return f, rest, r
}
func TestAPIClientGRPCHostActualDescribeAdmissionAndBorrowedExecutor(t *testing.T) {
	f, rest, r := newGRPCRuntimeFixture(t)
	h := dispatchAPIClientGRPC(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)
	if r.executor != rest.executor || r.executor.State() != f.store {
		t.Fatal("composition replaced REST resolution owner")
	}
	raw, _ := json.Marshal(map[string]string{"proto": hostGRPCProto})
	w := f.call(h, "POST", f.path("grpc/describe"), string(raw))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "hostfixture.Echo") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call(h, "GET", f.path("grpc/describe"), "")
	if w.Code != 405 || w.Header().Get("Allow") != "POST" {
		t.Fatal(w.Code, w.Header())
	}
	w = f.call(h, "POST", f.path("grpc/cache"), `{}`)
	if w.Code != 418 {
		t.Fatal("unimplemented route claimed", w.Code)
	}
	anonymous := httptest.NewRequest("POST", f.path("grpc/describe"), strings.NewReader("{"))
	anonymous.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, anonymous)
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	actor, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	sid := "absent-managed"
	actor.ManagedSessionID = &sid
	actor.Scope = &auth.SessionScope{SessionID: "scope", OTPPending: true}
	req := f.request("POST", f.path("grpc/describe"), "{")
	req = req.WithContext(context.WithValue(req.Context(), resolvedFeatureKey{}, actor))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal("managed floor must precede share/body", w.Code, w.Body.String())
	}
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	w = f.call(rest, "GET", f.path("collections"), "")
	if w.Code != 200 {
		t.Fatal("gRPC closed borrowed REST executor", w.Code, w.Body.String())
	}
	if _, e = r.engine.Describe(context.Background(), grpcclient.DescribeRequest{Proto: hostGRPCProto}); e == nil {
		t.Fatal("owned gRPC engine remained open")
	}
}
func TestAPIClientGRPCHostCloseJoinsOriginalBodyCallback(t *testing.T) {
	f, _, r := newGRPCRuntimeFixture(t)
	deadline := new(atomic.Bool)
	body := &notificationHostJoinBody{notificationHostBody: newNotificationHostBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: deadline}
	var once sync.Once
	release := func() { once.Do(func() { close(body.mayReturn) }) }
	defer release()
	defer body.notificationHostBody.Close()
	req := f.request("POST", f.path("grpc/describe"), "")
	req.Body = body
	req.Header.Set("Content-Type", "application/json")
	writer := &notificationHostWriter{ResponseRecorder: httptest.NewRecorder(), deadline: deadline, wrote: make(chan struct{})}
	handled := make(chan struct{})
	go func() { defer close(handled); r.ServeHTTP(writer, req) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("body not entered")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); r.Close() }()
	select {
	case <-body.started:
	case <-time.After(time.Second):
		t.Fatal("body interruption not entered")
	}
	select {
	case <-closed:
		t.Fatal("Close skipped body callback join")
	case <-time.After(20 * time.Millisecond):
	}
	if !deadline.Load() || body.beforeDeadline.Load() {
		t.Fatal("lost deadline before original Body.Close")
	}
	release()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close stayed blocked")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("HTTP stayed blocked")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed store closed", e)
	}
}
