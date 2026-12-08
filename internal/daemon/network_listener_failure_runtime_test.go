//go:build network_runtime

package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	"otto/internal/config"
	"otto/internal/settings"
	"otto/internal/state"
)

// ROOT ONLY: real private TLS/HTTP1.1 upgrade against the actual optional-lane
// owner. The sole failure injection is closing that owner's captured listener;
// parent, Store and client remain live until the strict completion predicate.
// Generic upgrade is intentional: actual full-Server auth/events are covered in
// TestCoordinatorNetworkActualServerTLSHealthEventsShutdown separately.
func TestCoordinatorNetworkUnexpectedServeFailureCancelsOwnedWebSocket(t *testing.T) {
	if os.Getenv("OTTO_NETWORK_TEST_PROCESS") != "1" {
		t.Skip("root-only actual TLS listener-failure gate; set OTTO_NETWORK_TEST_PROCESS=1 explicitly")
	}
	dir := t.TempDir()
	store, err := state.Open(context.Background(), filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = settings.New(store).Put(context.Background(), config.NetworkListenerSettingKey, json.RawMessage(`{"enabled":true,"port":0}`)); err != nil {
		t.Fatal(err)
	}
	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	handlerContext := make(chan context.Context, 1)
	handlerJoined := make(chan struct{})
	canceledByOwner := make(chan struct{})
	rescue := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		socket, upgradeErr := (&ws.Upgrader{}).Upgrade(w, q, nil)
		if upgradeErr != nil {
			t.Errorf("actual TLS upgrade: %v", upgradeErr)
			return
		}
		defer socket.Close()
		defer close(handlerJoined)
		handlerContext <- q.Context()
		if writeErr := socket.WriteMessage(ws.TextMessage, []byte("owned-request-ready")); writeErr != nil {
			t.Errorf("actual ready frame: %v", writeErr)
			return
		}
		select {
		case <-q.Context().Done():
			close(canceledByOwner)
		case <-rescue: // Emergency cleanup only, after a failed strict assertion.
		}
	})
	cfg := config.Config{DataDir: filepath.Join(dir, "material"), Port: 0}
	owner := newNetworkListener(cfg, store, handler, slog.New(slog.NewTextHandler(io.Discard, nil)))
	owner.drainCap = 200 * time.Millisecond
	var captured net.Listener
	owner.listen = func(ctx context.Context, network, address string) (net.Listener, error) {
		if network != "tcp4" || address != "0.0.0.0:0" {
			t.Errorf("unexpected source bind input %s %s", network, address)
		}
		listener, listenErr := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
		if listenErr == nil {
			captured = listener
		}
		return listener, listenErr
	}
	var client *ws.Conn
	defer func() {
		// Success above must happen WITHOUT these rescue actions. Cleanup cancels
		// and joins this fixture before its borrowed Store may be closed.
		cancelParent()
		close(rescue)
		if client != nil {
			_ = client.Close()
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		closeErr := owner.Close(cleanup)
		if !owner.ShutdownComplete() {
			t.Errorf("owned optional lane did not join during cleanup: %v", closeErr)
		}
	}()
	if err = owner.Start(parent); err != nil {
		t.Fatal(err)
	}
	if captured == nil {
		t.Fatal("actual owned listener was not captured")
	}
	_, port, err := net.SplitHostPort(captured.Addr().String())
	if err != nil || port == "0" || port == "" {
		t.Fatal("actual private port missing", err)
	}
	certPEM, err := os.ReadFile(cfg.NetworkTLSFiles().CertPath)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatal("actual generated private certificate missing")
	}
	dialer := ws.Dialer{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}}, HandshakeTimeout: 2 * time.Second}
	var response *http.Response
	client, response, err = dialer.Dial("wss://"+net.JoinHostPort("127.0.0.1", port)+"/private-owned-upgrade", nil)
	if err != nil {
		if response != nil {
			_ = response.Body.Close()
		}
		t.Fatal("actual trusted TLS WebSocket upgrade", err)
	}
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	kind, body, err := client.ReadMessage()
	if err != nil || kind != ws.TextMessage || string(body) != "owned-request-ready" {
		t.Fatal("actual upgraded handler did not send ready frame", err)
	}
	var request context.Context
	select {
	case request = <-handlerContext:
	case <-time.After(2 * time.Second):
		t.Fatal("actual request context missing")
	}
	if parent.Err() != nil || request.Err() != nil {
		t.Fatal("fixture was already canceled before failure")
	}
	// Do NOT cancel parent, call owner.Close or close the client here: each could
	// conceal a join-before-cancel deadlock on unexpected ServeTLS failure.
	if err = captured.Close(); err != nil {
		t.Fatal("close only captured owned listener", err)
	}
	select {
	case <-owner.done:
	case <-time.After(2 * time.Second):
		t.Fatal("unexpected optional Serve failure did not cancel/join owned TLS WebSocket while parent remained live")
	}
	if !owner.ShutdownComplete() {
		t.Fatal("owner completion not observable")
	}
	if parent.Err() != nil {
		t.Fatal("optional failure canceled borrowed parent", parent.Err())
	}
	if request.Err() == nil {
		t.Fatal("owned request context survived Serve failure")
	}
	select {
	case <-canceledByOwner:
	default:
		t.Fatal("handler did not observe owned-context cancellation")
	}
	select {
	case <-handlerJoined:
	default:
		t.Fatal("owner joined before actual upgraded handler returned")
	}
	if _, live := owner.LivePort(); live {
		t.Fatal("failed optional lane still advertised live")
	}
	if err = store.Reader.PingContext(parent); err != nil {
		t.Fatal("optional failure closed borrowed Reader", err)
	}
	if err = store.Writer.PingContext(parent); err != nil {
		t.Fatal("optional failure closed borrowed Writer", err)
	}
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	for {
		_, _, readErr := client.ReadMessage()
		if readErr == nil {
			continue
		}
		var timeout net.Error
		if errors.As(readErr, &timeout) && timeout.Timeout() {
			t.Fatal("owned TLS WebSocket survived completion", readErr)
		}
		break
	}
	// Preserve the actual Serve failure diagnostic; completion is not fake success.
	cleanup, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err = owner.Close(cleanup); err == nil || !errors.Is(err, net.ErrClosed) {
		t.Fatal("unexpected listener failure diagnostic lost", err)
	}
	if parent.Err() != nil {
		t.Fatal("owner.Close revoked borrowed parent")
	}
}
