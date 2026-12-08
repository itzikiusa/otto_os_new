package websocket

import (
	"context"
	"net/http"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
)

type cancellableOwners struct{ entered, stopped chan struct{} }

func (o *cancellableOwners) SessionOwner(ctx context.Context, _ string) (*string, error) {
	close(o.entered)
	<-ctx.Done()
	close(o.stopped)
	return nil, ctx.Err()
}

type cancellableAuthenticator struct{ entered, stopped chan struct{} }

func (a *cancellableAuthenticator) Authenticate(ctx context.Context, _ string) (auth.Context, error) {
	close(a.entered)
	<-ctx.Done()
	close(a.stopped)
	return auth.Context{}, core.Error{Kind: core.Internal, Detail: ctx.Err().Error()}
}
func waitClosed(t *testing.T, ch <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal(label)
	}
}
func TestEventCloseCancelsAndJoinsActiveOwnerLookup(t *testing.T) {
	_, bus, server, handler := fixture(t)
	owners := &cancellableOwners{make(chan struct{}), make(chan struct{})}
	handler.config.Owners = owners
	c := dial(t, server)
	c.WriteMessage(ws.TextMessage, []byte(`{"type":"subscribe","topics":[]}`))
	readObject(t, c)
	bus.Publish(events.SessionRemoved{SessionID: "s", WorkspaceID: "w"})
	waitClosed(t, owners.entered, "owner lookup never started")
	done := make(chan struct{})
	go func() { handler.Close(); close(done) }()
	waitClosed(t, owners.stopped, "owner lookup context not canceled")
	waitClosed(t, done, "transport close did not join handler")
	c.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, e := c.ReadMessage(); e == nil {
		t.Fatal("closed transport retained socket")
	}
	handler.Close()
}
func TestEventCloseCancelsPendingAuthenticationBeforeUpgrade(t *testing.T) {
	_, _, server, handler := fixture(t)
	a := &cancellableAuthenticator{make(chan struct{}), make(chan struct{})}
	handler.config.Authenticator = a
	clientCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, _ := http.NewRequestWithContext(clientCtx, "GET", server.URL+"/ws/events", nil)
	request.Header.Set("Connection", "Upgrade")
	request.Header.Set("Upgrade", "websocket")
	request.Header.Set("Sec-WebSocket-Key", canonicalChallenge)
	request.Header.Set("Sec-WebSocket-Version", "13")
	request.Header.Set("Sec-WebSocket-Protocol", "otto-bearer, valid")
	responseDone := make(chan struct{})
	go func() {
		response, e := http.DefaultClient.Do(request)
		if e == nil {
			response.Body.Close()
		}
		close(responseDone)
	}()
	waitClosed(t, a.entered, "authentication never started")
	done := make(chan struct{})
	go func() { handler.Close(); close(done) }()
	waitClosed(t, a.stopped, "authentication context not canceled")
	waitClosed(t, done, "transport did not join pending authentication")
	waitClosed(t, responseDone, "pending request not released")
}
func TestEventCloseJoinsUIUnregisterAndRefusesNewHandlers(t *testing.T) {
	_, _, server, handler := fixture(t)
	bridge := &fakeUIBridge{frames: make(chan string, 1), registered: make(chan struct{}), removed: make(chan struct{})}
	handler.config.UIBridge = bridge
	c := dial(t, server)
	waitClosed(t, bridge.registered, "UI registration absent")
	handler.Close()
	waitClosed(t, bridge.removed, "UI unregister retained after Close")
	c.Close()
	response, e := http.Get(server.URL + "/ws/events")
	if e != nil {
		t.Fatal(e)
	}
	response.Body.Close()
	if response.StatusCode != 503 {
		t.Fatal(response.StatusCode)
	}
}
